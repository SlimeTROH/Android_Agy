package service

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/skip2/go-qrcode"
)

//go:embed pair.html
var pairPage []byte

type pairing struct {
	host      *remoteHost
	client    *http.Client
	mode      string
	publicURL string
	tlsPin    string
	mu        sync.RWMutex
	current   protocol.PairCreateResponse
	svg       string
	refresh   chan rotationRequest
}

type rotationRequest struct {
	ctx   context.Context
	reply chan rotationResult
}

type rotationResult struct {
	status localPairStatus
	err    error
}

type localPairStatus struct {
	HostID          string              `json:"hostId"`
	HostName        string              `json:"hostName"`
	Mode            string              `json:"mode"`
	RelayWS         string              `json:"relayWs"`
	PublicURL       string              `json:"publicUrl"`
	Connected       bool                `json:"connected"`
	TLSPinned       bool                `json:"tlsPinned"`
	TLSPin          string              `json:"tlsPin"`
	PairCode        string              `json:"pairCode"`
	PairExpiresAt   *time.Time          `json:"pairExpiresAt"`
	QRPayload       *protocol.PairingQR `json:"qrPayload"`
	QRSVGDataURL    string              `json:"qrSvgDataUrl"`
	E2EEEnabled     bool                `json:"e2eeEnabled"`
	E2EEFingerprint string              `json:"e2eeFingerprint,omitempty"`
	RelayLink       string              `json:"relayLink"`
}

func newPairing(host *remoteHost, mode, publicURL, tlsPin string, transport http.RoundTripper) *pairing {
	return &pairing{
		host: host, mode: mode, publicURL: publicURL, tlsPin: tlsPin,
		client: &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		refresh: make(chan rotationRequest, 1),
	}
}

func (p *pairing) run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var lastError string
	for ctx.Err() == nil {
		var request rotationRequest
		select {
		case <-ctx.Done():
			return
		case request = <-p.refresh:
			if request.ctx != nil && request.ctx.Err() != nil {
				continue
			}
		case <-timer.C:
		}
		expiresAt, err := p.rotate(ctx)
		wait := 3 * time.Second
		if err == nil {
			wait = max(time.Until(expiresAt)-20*time.Second, wait)
			lastError = ""
		} else if ctx.Err() == nil && err.Error() != lastError {
			lastError = err.Error()
			fmt.Fprintf(p.host.errors, "Pairing code: %v\n", err)
		}
		if request.reply != nil {
			request.reply <- rotationResult{status: p.status(), err: err}
		}
		timer.Reset(wait)
	}
}

func (p *pairing) rotate(ctx context.Context) (time.Time, error) {
	pair, err := p.create(ctx)
	if err != nil {
		return time.Time{}, err
	}
	code, err := qrcode.New(pair.QR.URI(), qrcode.Medium)
	if err != nil {
		return time.Time{}, err
	}
	bitmap := code.Bitmap()
	svg := qrSVG(bitmap)
	p.mu.Lock()
	p.current, p.svg = pair, svg
	p.mu.Unlock()
	fmt.Fprintf(p.host.output, "\nPair at %s with code %s (expires %s)\n%s\n",
		pair.QR.RelayURL, pair.PairCode, pair.ExpiresAt.Local().Format("15:04:05"), terminalQR(bitmap))
	return pair.ExpiresAt, nil
}

func (p *pairing) create(ctx context.Context) (protocol.PairCreateResponse, error) {
	var result protocol.PairCreateResponse
	input := protocol.PairCreateRequest{HostID: p.host.id.ID}
	if len(p.host.key) == 0 {
		input.HostName = p.host.name
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.host.restURL+"/api/v1/pair/create", bytes.NewReader(protocol.JSON(input)))
	if err != nil {
		return result, err
	}
	request.Header = p.host.headers()
	request.Header.Set("Content-Type", "application/json")
	response, err := p.client.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return result, fmt.Errorf("relay pair/create returned HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return result, err
	}
	if result.QR.Version != protocol.Version || result.QR.HostID != p.host.id.ID ||
		result.PairCode == "" || result.QR.PairToken == "" || !result.ExpiresAt.After(time.Now()) {
		return result, errors.New("relay returned invalid pairing details")
	}
	result.QR.TLSPin = p.tlsPin
	result.QR.E2EEKey = p.host.id.E2EEKey
	result.QR.HostName = p.host.name
	result.QR.RelayURL = p.publicURL
	return result, nil
}

func (p *pairing) status() localPairStatus {
	p.mu.RLock()
	current, svg := p.current, p.svg
	p.mu.RUnlock()
	status := localPairStatus{
		HostID: p.host.id.ID, HostName: p.host.name, Mode: p.mode,
		RelayWS: p.host.socketURL, PublicURL: p.publicURL, Connected: p.host.online.Load(),
		TLSPinned: p.tlsPin != "", TLSPin: p.tlsPin,
		E2EEEnabled: len(p.host.key) != 0,
		RelayLink:   (protocol.RelayLink{PublicURL: p.publicURL, TLSPin: p.tlsPin}).String(),
	}
	if status.E2EEEnabled {
		status.E2EEFingerprint = e2ee.KeyFingerprint(p.host.key)
	}
	if current.QR.RelayURL != "" {
		status.PublicURL = current.QR.RelayURL
	}
	if current.ExpiresAt.After(time.Now()) {
		status.PairCode, status.PairExpiresAt, status.QRPayload = current.PairCode, &current.ExpiresAt, &current.QR
		status.QRSVGDataURL = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
	}
	return status
}

func isLoopbackPairRequest(request *http.Request) bool {
	peer, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	host, _, err := net.SplitHostPort(request.Host)
	if err != nil {
		host = request.Host
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func isPairAPIOrigin(request *http.Request) bool {
	if origin := request.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "http://"+request.Host) {
		return false
	}
	switch request.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		return false
	default:
		return true
	}
}

func writePairJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (p *pairing) serveRotation(w http.ResponseWriter, request *http.Request) {
	ctx, cancel := context.WithTimeout(request.Context(), 12*time.Second)
	defer cancel()
	queued := rotationRequest{ctx: ctx, reply: make(chan rotationResult, 1)}
	select {
	case p.refresh <- queued:
	case <-ctx.Done():
		writePairJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pair rotation timed out"})
		return
	}
	select {
	case result := <-queued.reply:
		if result.err != nil {
			writePairJSON(w, http.StatusBadGateway, map[string]string{"error": "relay pairing rotation failed"})
			return
		}
		writePairJSON(w, http.StatusOK, result.status)
	case <-ctx.Done():
		writePairJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "pair rotation timed out"})
	}
}

func (p *pairing) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if !isLoopbackPairRequest(request) {
		http.Error(w, "pairing page requires a loopback address", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	if (strings.HasPrefix(request.URL.Path, "/api/") || request.URL.Path == "/pair/status") && !isPairAPIOrigin(request) {
		writePairJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin pairing API request"})
		return
	}
	switch {
	case request.Method == http.MethodGet && request.URL.Path == "/api/status":
		writePairJSON(w, http.StatusOK, p.status())
	case request.Method == http.MethodPost && request.URL.Path == "/api/pair/rotate":
		p.serveRotation(w, request)
	case request.Method == http.MethodGet && request.URL.Path == "/pair":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(pairPage)
	case request.Method == http.MethodGet && request.URL.Path == "/pair/status":
		p.mu.RLock()
		current, svg := p.current, p.svg
		p.mu.RUnlock()
		status := struct {
			Online          bool      `json:"online"`
			PairCode        string    `json:"pairCode,omitempty"`
			RelayURL        string    `json:"relayUrl,omitempty"`
			ExpiresAt       time.Time `json:"expiresAt,omitzero"`
			SVG             string    `json:"svg,omitempty"`
			PairingURI      string    `json:"pairingUri,omitempty"`
			E2EEFingerprint string    `json:"e2eeFingerprint,omitempty"`
		}{Online: p.host.online.Load()}
		if len(p.host.key) != 0 {
			status.E2EEFingerprint = e2ee.KeyFingerprint(p.host.key)
		}
		if current.ExpiresAt.After(time.Now()) {
			status.PairCode, status.RelayURL, status.ExpiresAt, status.SVG = current.PairCode, current.QR.RelayURL, current.ExpiresAt, svg
			status.PairingURI = current.QR.URI()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status)
	case request.Method == http.MethodPost && request.URL.Path == "/pair/refresh":
		if request.Header.Get("X-AGY-Pair-UI") != "1" {
			http.Error(w, "missing pairing UI header", http.StatusForbidden)
			return
		}
		select {
		case p.refresh <- rotationRequest{}:
		default:
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		http.NotFound(w, request)
	}
}

func qrSVG(bitmap [][]bool) string {
	var svg strings.Builder
	size := len(bitmap)
	fmt.Fprintf(&svg, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" role="img" aria-label="AndroidAgy pairing QR code" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="white"/><path d="`, size, size, size, size)
	for y, row := range bitmap {
		for x := 0; x < len(row); {
			if !row[x] {
				x++
				continue
			}
			start := x
			for x < len(row) && row[x] {
				x++
			}
			fmt.Fprintf(&svg, "M%d %dh%dv1h-%dz", start, y, x-start, x-start)
		}
	}
	svg.WriteString(`" fill="black"/></svg>`)
	return svg.String()
}

func terminalQR(bitmap [][]bool) string {
	var qr strings.Builder
	for _, row := range bitmap {
		for _, dark := range row {
			if dark {
				qr.WriteString("##")
			} else {
				qr.WriteString("  ")
			}
		}
		qr.WriteByte('\n')
	}
	return qr.String()
}
