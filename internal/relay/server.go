package relay

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

const (
	defaultReplayEvents   = 128
	defaultReplayBytes    = 512 << 10
	defaultReplaySessions = 64
	requestTimeout        = 2 * time.Minute
	maxPendingPerClient   = 64
)

type Config struct {
	Store          *auth.Store
	EnrollmentKey  string
	OpenEnrollment bool
	MaxHosts       int
	PublicURL      string
	Mode           string
	ReplayEvents   int
	ReplayBytes    int
	ReplaySessions int
}

type hostState struct {
	peer     *peer
	lastSeen time.Time
	nextSeq  uint64
	sessions map[string]*replayBuffer
}

type pendingRequest struct {
	host     *peer
	client   *peer
	request  protocol.Envelope
	deadline time.Time
}

type Server struct {
	config    Config
	publicURL string
	clientURL string
	handler   http.Handler
	upgrader  websocket.Upgrader

	mu           sync.Mutex
	hosts        map[string]*hostState
	clients      map[*peer]struct{}
	pending      map[string]pendingRequest
	nextRequest  uint64
	closed       bool
	stop         chan struct{}
	claimLimits  map[string]claimLimit
	attachments  attachmentStore
	enrollmentMu sync.Mutex
	enrollLimits map[string]claimLimit
}

var errEnrollmentRate = errors.New("too many host enrollments from this IP")

func New(config Config) (*Server, error) {
	if config.Store == nil {
		return nil, errors.New("relay authentication store is required")
	}
	if config.EnrollmentKey != "" && len(config.EnrollmentKey) < 32 {
		return nil, errors.New("host enrollment key must contain at least 32 bytes")
	}
	base, err := url.Parse(config.PublicURL)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		base.Path != "" && base.Path != "/" || base.Scheme != "http" && base.Scheme != "https" {
		return nil, errors.New("relay public URL must be an HTTP(S) origin")
	}
	if config.Mode == "" {
		config.Mode = "relay"
	}
	if config.Mode != "relay" && config.Mode != "direct" {
		return nil, errors.New("relay mode must be relay or direct")
	}
	if config.ReplayEvents <= 0 {
		config.ReplayEvents = defaultReplayEvents
	}
	if config.ReplayBytes <= 0 {
		config.ReplayBytes = defaultReplayBytes
	}
	if config.ReplaySessions <= 0 {
		config.ReplaySessions = defaultReplaySessions
	}
	if config.MaxHosts <= 0 {
		config.MaxHosts = 10000
	}
	base.Path = ""
	publicURL := base.String()
	base.Path = "/ws/client"
	if base.Scheme == "https" {
		base.Scheme = "wss"
	} else {
		base.Scheme = "ws"
	}
	server := &Server{
		config: config, publicURL: publicURL, clientURL: base.String(),
		hosts: make(map[string]*hostState), clients: make(map[*peer]struct{}),
		pending: make(map[string]pendingRequest), stop: make(chan struct{}), claimLimits: make(map[string]claimLimit),
		enrollLimits: make(map[string]claimLimit),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", server.health)
	mux.HandleFunc("GET /api/v1/relay/info", server.info)
	mux.HandleFunc("GET /api/v1/hosts", server.listHosts)
	mux.HandleFunc("POST /api/v1/pair/create", server.createPairing)
	mux.HandleFunc("POST /api/v1/pair/claim", server.claimPairing)
	mux.HandleFunc("POST /api/v1/devices/revoke", server.revokeDevice)
	mux.HandleFunc("POST /api/v1/attachments", server.uploadAttachment)
	mux.HandleFunc("GET /api/v1/attachments/{id}", server.downloadAttachment)
	mux.HandleFunc("POST /api/v1/host/attachments", server.uploadHostAttachment)
	mux.HandleFunc("GET /api/v1/client/attachments/{id}", server.downloadClientAttachment)
	mux.HandleFunc("GET /ws/host", server.hostSocket)
	mux.HandleFunc("GET /ws/client", server.clientSocket)
	server.handler = mux
	go server.expire()
	return server, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Close terminates upgraded WebSocket connections as well as the relay maintenance loop.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	close(s.stop)
	s.attachments.close()
	for _, state := range s.hosts {
		if state.peer != nil {
			state.peer.close()
		}
	}
	for client := range s.clients {
		client.close()
	}
	return nil
}

func (s *Server) authenticateHost(r *http.Request, id, name string) (auth.Host, error) {
	secret := bearerToken(r)
	key := r.Header.Get(protocol.HeaderEnrollmentKey)
	expected := sha256.Sum256([]byte(s.config.EnrollmentKey))
	provided := sha256.Sum256([]byte(key))
	allowEnroll := s.config.EnrollmentKey != "" && subtle.ConstantTimeCompare(expected[:], provided[:]) == 1
	if !s.config.OpenEnrollment {
		return s.config.Store.AuthenticateHost(id, name, secret, allowEnroll, s.config.MaxHosts)
	}
	s.enrollmentMu.Lock()
	defer s.enrollmentMu.Unlock()
	if _, exists := s.config.Store.Host(id); exists {
		return s.config.Store.AuthenticateHost(id, name, secret, false)
	}
	if r.URL.Path != "/ws/host" && r.URL.Path != "/api/v1/pair/create" {
		return auth.Host{}, auth.ErrUnauthorized
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return auth.Host{}, auth.ErrUnauthorized
	}
	limit := s.enrollLimits[ip]
	now := time.Now()
	if !now.Before(limit.reset) {
		limit = claimLimit{reset: now.Add(time.Hour)}
	}
	if limit.count >= 10 {
		return auth.Host{}, errEnrollmentRate
	}
	host, err := s.config.Store.AuthenticateHost(id, name, secret, true, s.config.MaxHosts)
	if err == nil {
		limit.count++
		s.enrollLimits[ip] = limit
	}
	return host, err
}

func (s *Server) hostInfoLocked(hostID string) protocol.HostInfo {
	host, _ := s.config.Store.Host(hostID)
	info := protocol.HostInfo{ID: hostID, Name: host.Name, Mode: s.config.Mode}
	if state := s.hosts[hostID]; state != nil {
		info.Online = state.peer != nil
		info.LastSeen = state.lastSeen
	}
	return info
}

func (s *Server) presenceLocked(hostID string) protocol.Envelope {
	return protocol.Envelope{
		Version: protocol.Version, Type: protocol.TypeEvent, Method: protocol.MethodHostStatus,
		HostID: hostID, Data: protocol.JSON(s.hostInfoLocked(hostID)),
	}
}

func (s *Server) expire() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case now := <-ticker.C:
			s.attachments.expire(now)
			s.enrollmentMu.Lock()
			for ip, limit := range s.enrollLimits {
				if !now.Before(limit.reset) {
					delete(s.enrollLimits, ip)
				}
			}
			s.enrollmentMu.Unlock()
			s.mu.Lock()
			for id, pending := range s.pending {
				if !now.Before(pending.deadline) {
					s.removePendingLocked(id, pending)
					pending.client.enqueue(protocol.Failure(pending.request, protocol.CodeTimeout, "host response timed out"))
				}
			}
			for key, limit := range s.claimLimits {
				if !now.Before(limit.reset) {
					delete(s.claimLimits, key)
				}
			}
			s.mu.Unlock()
		}
	}
}
