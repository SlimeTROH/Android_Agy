package relay

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

const (
	pongWait    = 60 * time.Second
	pingPeriod  = 20 * time.Second
	writeWait   = 10 * time.Second
	sendBacklog = 128
)

type peer struct {
	conn      *websocket.Conn
	hostID    string
	deviceID  string
	expiresAt time.Time
	send      chan protocol.Envelope
	done      chan struct{}
	once      sync.Once
	pending   int // guarded by Server.mu
}

func newPeer(conn *websocket.Conn, hostID string) *peer {
	return &peer{conn: conn, hostID: hostID, send: make(chan protocol.Envelope, sendBacklog), done: make(chan struct{})}
}

func (p *peer) close() {
	p.once.Do(func() {
		close(p.done)
		_ = p.conn.Close()
	})
}

func (p *peer) enqueue(frame protocol.Envelope) bool {
	select {
	case <-p.done:
		return false
	default:
	}
	select {
	case p.send <- frame:
		return true
	default:
		p.close()
		return false
	}
}

func (p *peer) writeLoop() {
	defer p.close()
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case frame := <-p.send:
			if p.expired() || p.conn.SetWriteDeadline(time.Now().Add(writeWait)) != nil || p.conn.WriteJSON(frame) != nil {
				return
			}
		case now := <-ticker.C:
			if p.expired() || p.conn.WriteControl(websocket.PingMessage, nil, now.Add(writeWait)) != nil {
				return
			}
		}
	}
}

func (p *peer) expired() bool {
	return !p.expiresAt.IsZero() && !time.Now().Before(p.expiresAt)
}

func (s *Server) hostSocket(w http.ResponseWriter, r *http.Request) {
	host, err := s.authenticateHost(r, r.Header.Get(protocol.HeaderHostID), r.Header.Get(protocol.HeaderHostName))
	if err != nil {
		writeHostAuthError(w, err)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	p := newPeer(conn, host.ID)
	defer p.close()
	if !s.registerHost(p) {
		return
	}
	defer s.unregister(p)
	s.readPeer(p, true)
}

func (s *Server) clientSocket(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	device, err := s.config.Store.AuthenticateDevice(token)
	if err != nil {
		writeError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "invalid device token")
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	p := newPeer(conn, device.HostID)
	p.deviceID = device.ID
	p.expiresAt = device.ExpiresAt
	defer p.close()
	if !s.registerClient(p, token) {
		return
	}
	defer s.unregister(p)
	s.readPeer(p, false)
}

func (s *Server) registerHost(p *peer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	state := s.hosts[p.hostID]
	if state == nil {
		state = &hostState{sessions: make(map[string]*replayBuffer)}
		s.hosts[p.hostID] = state
	}
	if old := state.peer; old != nil {
		old.close()
		s.failPendingLocked(old, "host connection was replaced")
	}
	state.peer = p
	state.lastSeen = time.Now().UTC()
	s.broadcastLocked(s.presenceLocked(p.hostID))
	return true
}

func (s *Server) registerClient(p *peer, token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	// Check again under the relay lock to serialize socket registration with revocation.
	if _, err := s.config.Store.AuthenticateDevice(token); err != nil {
		return false
	}
	s.clients[p] = struct{}{}
	p.enqueue(s.presenceLocked(p.hostID))
	return true
}

func (s *Server) unregister(p *peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.deviceID != "" {
		delete(s.clients, p)
		for id, pending := range s.pending {
			if pending.client == p {
				s.removePendingLocked(id, pending)
			}
		}
		return
	}
	state := s.hosts[p.hostID]
	if state == nil || state.peer != p {
		return
	}
	state.peer = nil
	state.lastSeen = time.Now().UTC()
	s.failPendingLocked(p, "host disconnected")
	if !s.closed {
		s.broadcastLocked(s.presenceLocked(p.hostID))
	}
}

func (s *Server) readPeer(p *peer, host bool) {
	p.conn.SetReadLimit(protocol.MaxFrameBytes)
	if p.conn.SetReadDeadline(time.Now().Add(pongWait)) != nil {
		return
	}
	p.conn.SetPongHandler(func(string) error {
		if host {
			s.mu.Lock()
			if state := s.hosts[p.hostID]; state != nil && state.peer == p {
				state.lastSeen = time.Now().UTC()
			}
			s.mu.Unlock()
		}
		return p.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	go p.writeLoop()
	for {
		kind, data, err := p.conn.ReadMessage()
		if err != nil || kind != websocket.TextMessage || p.expired() {
			return
		}
		var frame protocol.Envelope
		if err := json.Unmarshal(data, &frame); err != nil {
			return
		}
		if host {
			s.fromHost(p, frame)
		} else {
			s.fromClient(p, frame)
		}
	}
}

func (s *Server) fromClient(p *peer, frame protocol.Envelope) {
	if frame.HostID == "" {
		frame.HostID = p.hostID
	}
	if frame.Version != protocol.Version || frame.Type != protocol.TypeRequest || len(frame.ID) == 0 || len(frame.ID) > 128 ||
		len(frame.Method) == 0 || len(frame.Method) > 128 || len(frame.SessionID) > 256 || frame.Seq != 0 || frame.Error != nil {
		p.enqueue(protocol.Failure(frame, protocol.CodeBadRequest, "invalid request envelope"))
		return
	}
	if frame.HostID != p.hostID {
		p.enqueue(protocol.Failure(frame, protocol.CodeForbidden, "device is not paired to this host"))
		return
	}
	if s.config.OpenEnrollment && (frame.Method != protocol.MethodEncryptedFrame && frame.Method != protocol.MethodEventsReplay ||
		frame.SessionID != "" && !isOpaqueBucket(frame.SessionID)) {
		p.enqueue(protocol.Failure(frame, protocol.CodeForbidden, "end-to-end encryption is required"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if frame.Method == protocol.MethodEventsReplay {
		s.replayLocked(p, frame)
		return
	}
	state := s.hosts[p.hostID]
	if state == nil || state.peer == nil {
		p.enqueue(protocol.Failure(frame, protocol.CodeHostOffline, "host is offline"))
		return
	}
	if p.pending >= maxPendingPerClient {
		p.enqueue(protocol.Failure(frame, protocol.CodeBusy, "too many pending requests"))
		return
	}
	s.nextRequest++
	forwarded := frame
	forwarded.ID = "r" + strconv.FormatUint(s.nextRequest, 36)
	if !state.peer.enqueue(forwarded) {
		p.enqueue(protocol.Failure(frame, protocol.CodeHostOffline, "host connection is unavailable"))
		return
	}
	frame.Data = nil
	s.pending[forwarded.ID] = pendingRequest{host: state.peer, client: p, request: frame, deadline: time.Now().Add(requestTimeout)}
	p.pending++
}

func (s *Server) fromHost(p *peer, frame protocol.Envelope) {
	if frame.Version != protocol.Version || frame.HostID != "" && frame.HostID != p.hostID {
		return
	}
	if s.config.OpenEnrollment && (frame.Method != protocol.MethodEncryptedFrame ||
		frame.SessionID != "" && !isOpaqueBucket(frame.SessionID)) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.hosts[p.hostID]
	if s.closed || state == nil || state.peer != p {
		return
	}
	state.lastSeen = time.Now().UTC()
	frame.HostID = p.hostID
	switch frame.Type {
	case protocol.TypeResponse:
		pending, exists := s.pending[frame.ID]
		if !exists || pending.host != p {
			return
		}
		s.removePendingLocked(frame.ID, pending)
		frame.ID = pending.request.ID
		frame.Method = pending.request.Method
		if frame.SessionID == "" {
			frame.SessionID = pending.request.SessionID
		}
		frame.Seq = 0
		pending.client.enqueue(frame)
	case protocol.TypeEvent:
		if frame.SessionID == "" || len(frame.SessionID) > 256 || frame.Error != nil ||
			frame.Method != protocol.MethodTimelineEvent && frame.Method != protocol.MethodSessionStatus && frame.Method != protocol.MethodEncryptedFrame {
			return
		}
		frame.ID = ""
		// A wall-clock base keeps cursors from a prior relay process outside the new event range.
		state.nextSeq = max(state.nextSeq+1, uint64(state.lastSeen.UnixMicro()))
		frame.Seq = state.nextSeq
		s.retainLocked(state, frame)
		s.broadcastLocked(frame)
	}
}

func isOpaqueBucket(bucket string) bool {
	if len(bucket) != 24 || !strings.HasPrefix(bucket, "b_") {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(bucket[2:])
	return err == nil && len(decoded) == 16
}

func (s *Server) broadcastLocked(frame protocol.Envelope) {
	for client := range s.clients {
		if client.hostID == frame.HostID {
			client.enqueue(frame)
		}
	}
}

func (s *Server) removePendingLocked(id string, pending pendingRequest) {
	delete(s.pending, id)
	pending.client.pending--
}

func (s *Server) failPendingLocked(host *peer, message string) {
	for id, pending := range s.pending {
		if pending.host == host {
			s.removePendingLocked(id, pending)
			pending.client.enqueue(protocol.Failure(pending.request, protocol.CodeHostOffline, message))
		}
	}
}
