package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

const (
	writeTimeout = 10 * time.Second
	readTimeout  = 70 * time.Second
	pingInterval = 25 * time.Second
	queueLimit   = 2048
	queueBytes   = 16 << 20
)

type eventQueue struct {
	mu     sync.Mutex
	events []protocol.Envelope
	bytes  int
	ready  chan struct{}
	drops  uint64
	errors io.Writer
}

func newEventQueue(errors io.Writer) *eventQueue {
	return &eventQueue{ready: make(chan struct{}, 1), errors: errors}
}

func (q *eventQueue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *eventQueue) push(event protocol.Envelope) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.events = append(q.events, event)
	q.bytes += len(event.Data)
	for len(q.events) > queueLimit || q.bytes > queueBytes {
		q.removeFirst()
		q.drops++
		if q.drops == 1 || q.drops%100 == 0 {
			fmt.Fprintf(q.errors, "Bridge event backlog full, dropped %d event(s)\n", q.drops)
		}
	}
	q.signal()
}

func (q *eventQueue) removeFirst() protocol.Envelope {
	event := q.events[0]
	q.events[0] = protocol.Envelope{}
	q.events = q.events[1:]
	q.bytes -= len(event.Data)
	return event
}

func (q *eventQueue) pop() (protocol.Envelope, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.events) == 0 {
		return protocol.Envelope{}, false
	}
	event := q.removeFirst()
	if len(q.events) > 0 {
		q.signal()
	}
	return event, true
}

func (q *eventQueue) restore(event protocol.Envelope) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.bytes+len(event.Data) > queueBytes || len(q.events) == queueLimit {
		q.drops++
		fmt.Fprintf(q.errors, "Bridge event backlog full after reconnect, dropped %d event(s)\n", q.drops)
		return
	}
	q.events = append(q.events, protocol.Envelope{})
	copy(q.events[1:], q.events)
	q.events[0] = event
	q.bytes += len(event.Data)
	q.signal()
}

type remoteHost struct {
	id            identity
	key           []byte
	name          string
	enrollmentKey string
	socketURL     string
	restURL       string
	tlsConfig     *tls.Config
	pending       *eventQueue
	execute       func(context.Context, protocol.Envelope) protocol.Envelope
	output        io.Writer
	errors        io.Writer
	online        atomic.Bool
	commands      sync.WaitGroup
	seenRequests  map[string]struct{}
	requestIDs    []string
	requestIndex  int
}

// Only the WebSocket reader adds request IDs. Keep duplicates out across
// reconnects even though Relay assigns a new outer ID each time.
func (host *remoteHost) acceptRequest(id string) bool {
	const replayWindow = 32768
	if _, seen := host.seenRequests[id]; seen {
		return false
	}
	if host.seenRequests == nil {
		host.seenRequests = make(map[string]struct{})
	}
	host.seenRequests[id] = struct{}{}
	if len(host.requestIDs) < replayWindow {
		host.requestIDs = append(host.requestIDs, id)
	} else {
		delete(host.seenRequests, host.requestIDs[host.requestIndex])
		host.requestIDs[host.requestIndex] = id
		host.requestIndex = (host.requestIndex + 1) % replayWindow
	}
	return true
}

func (host *remoteHost) sealResponse(request protocol.Envelope, inner protocol.EncryptedInner, response protocol.Envelope) protocol.Envelope {
	data := protocol.EncryptedInner{Method: inner.Method, SessionID: inner.SessionID, ReqID: inner.ReqID,
		Dir: e2ee.HostToClient, Data: response.Data, Error: response.Error}
	sealed, err := e2ee.SealFrame(host.key, host.id.ID, protocol.TypeResponse, data)
	if err != nil {
		data.Data = nil
		data.Error = &protocol.WireError{Code: protocol.CodePayloadTooLarge, Message: "response exceeds the encrypted frame limit"}
		sealed, err = e2ee.SealFrame(host.key, host.id.ID, protocol.TypeResponse, data)
		if err != nil {
			return protocol.Failure(request, protocol.CodeInternal, "could not encrypt response")
		}
	}
	sealed.ID = request.ID
	return sealed
}

func (host *remoteHost) headers() http.Header {
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+host.id.Secret)
	headers.Set(protocol.HeaderHostID, host.id.ID)
	if host.enrollmentKey != "" {
		headers.Set(protocol.HeaderEnrollmentKey, host.enrollmentKey)
	}
	validName := true
	for _, char := range host.name {
		if char < 32 || char > 126 {
			validName = false
			break
		}
	}
	if validName && len(host.key) == 0 {
		headers.Set(protocol.HeaderHostName, host.name)
	}
	return headers
}

func (host *remoteHost) dialer() websocket.Dialer {
	dialer := *websocket.DefaultDialer
	if host.tlsConfig != nil {
		dialer.TLSClientConfig = relayWebSocketTLSConfig(host.tlsConfig)
	}
	if relayShouldBypassProxy(host.socketURL, host.tlsConfig != nil) {
		dialer.Proxy = nil
	}
	return dialer
}

func (host *remoteHost) run(ctx context.Context) {
	dialer := host.dialer()
	backoff := time.Second
	for ctx.Err() == nil {
		conn, response, err := dialer.DialContext(ctx, host.socketURL, host.headers())
		if response != nil && response.Body != nil && err != nil {
			response.Body.Close()
			err = fmt.Errorf("HTTP %d: %w", response.StatusCode, err)
		}
		if err == nil {
			host.online.Store(true)
			fmt.Fprintln(host.output, "Host WebSocket connected")
			err = host.connected(ctx, conn)
			host.online.Store(false)
			backoff = time.Second
		}
		if ctx.Err() != nil {
			return
		}
		fmt.Fprintf(host.errors, "Host WebSocket: %v, reconnecting in %s\n", err, backoff)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(2*backoff, 30*time.Second)
	}
}

func (host *remoteHost) connected(parent context.Context, conn *websocket.Conn) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetReadLimit(protocol.MaxFrameBytes)
	conn.SetReadDeadline(time.Now().Add(readTimeout))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(readTimeout)) })
	responses := make(chan protocol.Envelope, 32)
	workers := make(chan struct{}, 16)
	writerDone := make(chan error, 1)
	go func() {
		writerDone <- host.writeLoop(ctx, conn, responses)
		conn.Close()
	}()
	for {
		var request protocol.Envelope
		if err := conn.ReadJSON(&request); err != nil {
			cancel()
			return errors.Join(err, <-writerDone)
		}
		if request.Type != protocol.TypeRequest || request.Version != protocol.Version || request.ID == "" {
			continue
		}
		inner, err := e2ee.OpenFrame(host.key, request, "")
		if request.HostID != host.id.ID || err != nil || len(inner.ReqID) > 128 ||
			len(inner.SessionID) > 256 || len(inner.Method) > 128 {
			request.SessionID = ""
			select {
			case responses <- protocol.Failure(request, protocol.CodeForbidden, "end-to-end encryption is required"):
			case <-ctx.Done():
				return <-writerDone
			}
			continue
		}
		if !host.acceptRequest(inner.ReqID) {
			select {
			case responses <- host.sealResponse(request, inner, protocol.Failure(request, protocol.CodeConflict, "duplicate encrypted request")):
			case <-ctx.Done():
				return <-writerDone
			}
			continue
		}
		plain := protocol.Envelope{Version: protocol.Version, Type: protocol.TypeRequest, ID: inner.ReqID,
			Method: inner.Method, HostID: host.id.ID, SessionID: inner.SessionID, Data: inner.Data}
		select {
		case workers <- struct{}{}:
			host.commands.Add(1)
			go func() {
				defer host.commands.Done()
				defer func() { <-workers }()
				requestCtx, stop := context.WithTimeout(ctx, 50*time.Second)
				defer stop()
				response := host.sealResponse(request, inner, host.execute(requestCtx, plain))
				select {
				case responses <- response:
				case <-ctx.Done():
				}
			}()
		default:
			select {
			case responses <- host.sealResponse(request, inner, protocol.Failure(request, protocol.CodeBusy, "bridge command limit reached")):
			case <-ctx.Done():
				return <-writerDone
			}
		}
	}
}

func (host *remoteHost) writeLoop(ctx context.Context, conn *websocket.Conn, responses <-chan protocol.Envelope) error {
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	write := func(envelope protocol.Envelope) error {
		data, err := json.Marshal(envelope)
		if err != nil {
			return err
		}
		if len(data) > protocol.MaxFrameBytes {
			if envelope.Type != protocol.TypeResponse {
				fmt.Fprintf(host.errors, "Bridge %s event exceeds WebSocket frame limit\n", envelope.Method)
				return nil
			}
			data = protocol.JSON(protocol.Failure(envelope, protocol.CodePayloadTooLarge, "response exceeds the WebSocket frame limit"))
		}
		if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return err
		}
		return conn.WriteMessage(websocket.TextMessage, data)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case response := <-responses:
			if err := write(response); err != nil {
				return err
			}
		case <-host.pending.ready:
			if event, ok := host.pending.pop(); ok {
				sealed, err := e2ee.SealFrame(host.key, host.id.ID, protocol.TypeEvent, protocol.EncryptedInner{
					Method: event.Method, SessionID: event.SessionID, Dir: e2ee.HostToClient, Data: event.Data,
				})
				if err != nil {
					fmt.Fprintln(host.errors, "Bridge could not encrypt event")
					continue
				}
				if err := write(sealed); err != nil {
					host.pending.restore(event)
					return err
				}
			}
		case <-ping.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				return err
			}
		}
	}
}
