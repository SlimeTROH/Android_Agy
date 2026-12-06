// Package acp manages Antigravity CLI sessions over its ACP stdio transport.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

var (
	ErrNotFound           = errors.New("ACP session not found")
	ErrBusy               = errors.New("ACP session has an active turn")
	ErrInvalidInput       = errors.New("invalid ACP input")
	ErrUnavailable        = errors.New("Antigravity CLI unavailable")
	ErrPermissionNotFound = errors.New("ACP permission request not pending")
)

const historyCapacity = 256

type Config struct {
	Command    string
	StatePath  string
	HomeDir    string
	AppDataDir string
	Env        []string
	Stderr     io.Writer
	Emit       func(protocol.TimelineEvent)
}

type Manager struct {
	config Config
	ctx    context.Context
	cancel context.CancelFunc

	transportMu sync.Mutex
	transport   *rpcClient
	turns       sync.WaitGroup

	mu          sync.Mutex
	sessions    map[string]*session
	permissions map[string]*pendingPermission
	commands    map[string][]protocol.CommandInfo

	discoveryMu  sync.Mutex
	discoveredAt time.Time
	discovered   []protocol.SessionSummary

	modelsMu       sync.Mutex
	modelsCachedAt time.Time
	models         []protocol.ModelInfo
}

type storedSession struct {
	Summary      protocol.SessionSummary `json:"summary"`
	ManualTitle  bool                    `json:"manualTitle,omitempty"`
	UsageHistory []usageReceipt          `json:"usageHistory,omitempty"`
	Preferences  *sessionPreferences     `json:"preferences,omitempty"`
}

type sessionPreferences struct {
	Model  string `json:"model,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type session struct {
	op sync.Mutex
	id string

	storedSession
	loaded      *rpcClient
	active      *rpcClient
	loading     bool
	historyRead bool
	cancelling  bool
	options     sessionResult
	history     []protocol.TimelineEvent
	grants      map[string]bool
	turn        *turnUsage
	nativeTurns int
}

func New(config Config) (*Manager, error) {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		config: config, ctx: ctx, cancel: cancel, sessions: make(map[string]*session),
		permissions: make(map[string]*pendingPermission), commands: make(map[string][]protocol.CommandInfo),
	}
	if config.StatePath == "" {
		return m, nil
	}
	data, err := os.ReadFile(config.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		cancel()
		return nil, fmt.Errorf("read ACP registry: %w", err)
	}
	var stored []storedSession
	if err := json.Unmarshal(data, &stored); err != nil {
		cancel()
		return nil, fmt.Errorf("decode ACP registry: %w", err)
	}
	for _, record := range stored {
		id := record.Summary.ID
		if id == "" || record.Summary.Engine != protocol.EngineACP || !record.Summary.ApprovalPolicy.Valid() || m.sessions[id] != nil {
			cancel()
			return nil, errors.New("ACP registry contains an invalid session")
		}
		record.Summary.Status = protocol.StatusIdle
		populateProject(&record.Summary)
		turns := 0
		if n := len(record.UsageHistory); n != 0 {
			turns = record.UsageHistory[n-1].Turn
		}
		m.sessions[id] = &session{id: id, storedSession: record, grants: make(map[string]bool), nativeTurns: turns}
	}
	return m, nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	m.cancel()
	m.mu.Unlock()
	m.transportMu.Lock()
	if m.transport != nil {
		m.transport.close()
		m.transport = nil
	}
	m.transportMu.Unlock()
	m.turns.Wait()
	return nil
}

func (m *Manager) client(ctx context.Context) (*rpcClient, error) {
	m.transportMu.Lock()
	defer m.transportMu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.transport != nil && m.transport.alive() {
		return m.transport, nil
	}
	args := []string{"acp", "--stdio"}
	if m.config.AppDataDir != "" {
		args = append(args, "--app-data-dir", m.config.AppDataDir)
	}
	cmd, err := m.command(args...)
	if err != nil {
		return nil, err
	}
	client, err := startRPC(cmd, m.handleFrame)
	if err != nil {
		return nil, fmt.Errorf("%w: start agy acp: %v", ErrUnavailable, err)
	}
	initializeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	var initialize struct {
		ProtocolVersion int `json:"protocolVersion"`
		Capabilities    struct {
			Prompt struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
		} `json:"agentCapabilities"`
	}
	params := map[string]any{
		"protocolVersion": 1, "clientCapabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "AndroidAgy", "version": "1.4.0"},
	}
	if err := client.call(initializeCtx, "initialize", params, &initialize); err != nil {
		client.close()
		return nil, fmt.Errorf("initialize ACP: %w", err)
	}
	if initialize.ProtocolVersion != 1 {
		client.close()
		return nil, fmt.Errorf("%w: server selected ACP protocolVersion %d", ErrUnavailable, initialize.ProtocolVersion)
	}
	client.promptImages = initialize.Capabilities.Prompt.Image
	m.transport = client
	return client, nil
}

func (m *Manager) List() []protocol.SessionSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	summaries := make([]protocol.SessionSummary, 0, len(m.sessions))
	for _, session := range m.sessions {
		summaries = append(summaries, session.snapshot())
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].UpdatedAt.Equal(summaries[j].UpdatedAt) {
			return summaries[i].ID < summaries[j].ID
		}
		return summaries[i].UpdatedAt.After(summaries[j].UpdatedAt)
	})
	return summaries
}

func (m *Manager) find(id string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[id]
	if session == nil {
		return nil, ErrNotFound
	}
	return session, nil
}

func (m *Manager) Get(id string) (protocol.SessionSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if session := m.sessions[id]; session != nil {
		return session.snapshot(), nil
	}
	return protocol.SessionSummary{}, ErrNotFound
}

// snapshot overlays live observations without changing persisted turn totals.
// Callers hold Manager.mu.
func (s *session) snapshot() protocol.SessionSummary {
	summary := s.Summary
	if s.turn != nil && s.turn.latest != nil {
		var current protocol.SessionUsage
		if summary.Usage != nil {
			current = *summary.Usage
		}
		current.Latest = s.turn.latest
		summary.Usage = &current
	}
	return summary
}

func (m *Manager) History(ctx context.Context, id string, limit int) ([]protocol.TimelineEvent, error) {
	session, err := m.find(id)
	if err != nil {
		return nil, err
	}
	session.op.Lock()
	defer session.op.Unlock()
	_, active, err := m.sessionState(session)
	if err != nil {
		return nil, err
	}
	if active == nil && !session.historyRead {
		client, err := m.load(ctx, session)
		if err != nil {
			return nil, err
		}
		if !session.historyRead {
			if err := m.loadHistory(ctx, client, session); err != nil {
				return nil, err
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	limit = max(0, min(limit, len(session.history)))
	return append(make([]protocol.TimelineEvent, 0, limit), session.history[len(session.history)-limit:]...), nil
}

func (m *Manager) Create(ctx context.Context, input protocol.SessionCreate) (protocol.SessionSummary, error) {
	var empty protocol.SessionSummary
	if input.ApprovalPolicy == "" {
		input.ApprovalPolicy = protocol.ApprovalAsk
	}
	if !input.ApprovalPolicy.Valid() {
		return empty, fmt.Errorf("%w: approvalPolicy must be ask or auto", ErrInvalidInput)
	}
	directory, err := filepath.Abs(input.CWD)
	if err != nil {
		return empty, fmt.Errorf("%w: invalid workspace: %v", ErrInvalidInput, err)
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return empty, fmt.Errorf("%w: workspace is not a directory", ErrInvalidInput)
	}
	client, err := m.client(ctx)
	if err != nil {
		return empty, err
	}
	var options sessionResult
	params := sessionScope{CWD: directory, MCPServers: []any{}}
	if err := client.call(ctx, "session/new", params, &options); err != nil {
		return empty, err
	}
	if options.SessionID == "" {
		return empty, errors.New("ACP session/new returned an empty sessionId")
	}
	now := time.Now().UTC()
	title := strings.TrimSpace(input.Title)
	record := &session{
		id: options.SessionID, loaded: client, options: options, historyRead: true, grants: make(map[string]bool),
		storedSession: storedSession{
			ManualTitle: title != "",
			Preferences: &sessionPreferences{},
			Summary: protocol.SessionSummary{
				ID: options.SessionID, Engine: protocol.EngineACP, Title: title, CWD: directory,
				ApprovalPolicy: input.ApprovalPolicy, Status: protocol.StatusIdle, CreatedAt: now, UpdatedAt: now,
			},
		},
	}
	if title == "" {
		record.Summary.Title = filepath.Base(directory)
	}
	populateProject(&record.Summary)
	if input.ProjectID != "" {
		record.Summary.ProjectID = input.ProjectID
	}
	if err := configure(ctx, client, record, input.Model, input.Mode, input.Effort); err != nil {
		m.closeSession(client, record.id)
		return empty, err
	}
	record.options.apply(&record.Summary)
	record.recordPreferences(protocol.SessionUpdate{
		Model: &input.Model, Mode: &input.Mode, Effort: &input.Effort,
	})
	m.mu.Lock()
	if m.sessions[record.id] != nil {
		m.mu.Unlock()
		return empty, errors.New("ACP session/new returned an existing sessionId")
	}
	m.sessions[record.id] = record
	if err := m.saveLocked(); err != nil {
		delete(m.sessions, record.id)
		m.mu.Unlock()
		m.closeSession(client, record.id)
		return empty, err
	}
	summary := record.Summary
	m.mu.Unlock()
	m.emit(protocol.TimelineEvent{Type: protocol.EventStatusChange, SessionID: record.id, Status: summary.Status})
	return summary, nil
}

func populateProject(summary *protocol.SessionSummary) {
	if summary.ProjectID == "" {
		summary.ProjectID = protocol.ACPProjectID(summary.CWD)
	}
	if summary.ProjectName == "" && summary.CWD != "" {
		summary.ProjectName = filepath.Base(summary.CWD)
	}
	if summary.ProjectPath == "" {
		summary.ProjectPath = summary.CWD
	}
}

type sessionScope struct {
	SessionID  string `json:"sessionId,omitempty"`
	CWD        string `json:"cwd"`
	MCPServers []any  `json:"mcpServers"`
}

type sessionRef struct {
	SessionID string `json:"sessionId"`
}

func (m *Manager) load(ctx context.Context, s *session) (*rpcClient, error) {
	client, err := m.client(ctx)
	if err != nil || client == s.loaded {
		return client, err
	}
	m.mu.Lock()
	summary := s.Summary
	preferences := s.preferences()
	previousHistory, previousTurns := s.history, s.nativeTurns
	s.history = nil
	s.nativeTurns = 0
	s.loading = true
	m.mu.Unlock()
	loaded := false
	defer func() {
		m.mu.Lock()
		s.loading = false
		if !loaded {
			s.history, s.nativeTurns = previousHistory, previousTurns
		}
		m.mu.Unlock()
	}()
	var options sessionResult
	scope := sessionScope{SessionID: s.id, CWD: summary.CWD, MCPServers: []any{}}
	method := "session/load"
	if m.config.AppDataDir != "" {
		method = "session/resume"
	}
	err = client.call(ctx, method, scope, &options)
	var responseError *rpcError
	if method == "session/resume" && errors.As(err, &responseError) && (responseError.Code == -32601 ||
		responseError.Code == -32603 && responseError.Message == "Failed to read session "+s.id+"; retry, or load it with session/load") {
		method = "session/load"
		err = client.call(ctx, method, scope, &options)
	}
	if err != nil {
		return nil, sessionLoadError(s.id, err)
	}
	s.options = options
	if err := configure(ctx, client, s, preferences.Model, preferences.Mode, preferences.Effort); err != nil {
		m.closeSession(client, s.id)
		return nil, err
	}
	s.loaded = client
	m.mu.Lock()
	s.options.apply(&s.Summary)
	if method == "session/resume" && len(s.history) == 0 {
		// Resume restores control of the engine without replaying prior turns.
		s.history, s.nativeTurns = previousHistory, previousTurns
	} else {
		s.history = restoreUsageFooters(s.history, s.nativeTurns, s.UsageHistory)
		s.historyRead = true
	}
	loaded = true
	m.mu.Unlock()
	return client, nil
}

func sessionLoadError(id string, err error) error {
	var response *rpcError
	if errors.As(err, &response) && response.Code == -32002 && response.Message == "Session not found: "+id {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return err
}

// loadHistory collects the native replay without writing config options. ACP
// retains the current options when loading an already-resumed session.
// The caller holds s.op and has verified that there is no active turn.
func (m *Manager) loadHistory(ctx context.Context, client *rpcClient, s *session) error {
	m.mu.Lock()
	previousHistory, previousTurns := s.history, s.nativeTurns
	s.history, s.nativeTurns, s.loading = nil, 0, true
	cwd := s.Summary.CWD
	m.mu.Unlock()
	var options sessionResult
	err := client.call(ctx, "session/load", sessionScope{SessionID: s.id, CWD: cwd, MCPServers: []any{}}, &options)
	m.mu.Lock()
	defer m.mu.Unlock()
	s.loading = false
	if err != nil {
		s.history, s.nativeTurns = previousHistory, previousTurns
		return sessionLoadError(s.id, err)
	}
	s.historyRead = true
	if len(options.ConfigOptions) > 0 {
		s.options = options
		s.options.apply(&s.Summary)
	}
	s.history = restoreUsageFooters(s.history, s.nativeTurns, s.UsageHistory)
	return nil
}

func (m *Manager) closeSession(client *rpcClient, id string) {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancel()
	if err := client.call(ctx, "session/close", sessionRef{id}, nil); err != nil {
		m.log("close ACP session %s: %v", id, err)
	}
	m.mu.Lock()
	delete(m.commands, id)
	m.mu.Unlock()
}

func (m *Manager) sessionState(s *session) (protocol.SessionSummary, *rpcClient, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.id] != s {
		return protocol.SessionSummary{}, nil, ErrNotFound
	}
	return s.Summary, s.active, nil
}

func (m *Manager) Update(ctx context.Context, id string, input protocol.SessionUpdate) (protocol.SessionSummary, error) {
	session, err := m.find(id)
	if err != nil {
		return protocol.SessionSummary{}, err
	}
	if input.ApprovalPolicy != nil && !input.ApprovalPolicy.Valid() {
		return protocol.SessionSummary{}, fmt.Errorf("%w: approvalPolicy must be ask or auto", ErrInvalidInput)
	}
	session.op.Lock()
	defer session.op.Unlock()
	_, active, err := m.sessionState(session)
	if err != nil {
		return protocol.SessionSummary{}, err
	}
	changeConfig := input.Model != nil || input.Mode != nil || input.Effort != nil
	var configErr error
	if changeConfig {
		if active != nil {
			return protocol.SessionSummary{}, ErrBusy
		}
		client, err := m.load(ctx, session)
		if err != nil {
			return protocol.SessionSummary{}, err
		}
		configErr = configure(ctx, client, session, option(input.Model), option(input.Mode), option(input.Effort))
	}
	m.mu.Lock()
	before := session.storedSession
	if changeConfig {
		session.options.apply(&session.Summary)
	}
	if configErr == nil && input.Title != nil {
		session.Summary.Title = strings.TrimSpace(*input.Title)
		session.ManualTitle = session.Summary.Title != ""
		if !session.ManualTitle {
			session.Summary.Title = filepath.Base(session.Summary.CWD)
		}
	}
	if configErr == nil && input.ApprovalPolicy != nil {
		session.Summary.ApprovalPolicy = *input.ApprovalPolicy
	}
	if configErr == nil && input.Archived != nil {
		session.Summary.Archived = *input.Archived
	}
	if configErr == nil && changeConfig {
		session.recordPreferences(input)
	}
	session.Summary.UpdatedAt = time.Now().UTC()
	summary := session.Summary
	if err := m.saveLocked(); err != nil {
		session.storedSession = before
		m.mu.Unlock()
		return protocol.SessionSummary{}, errors.Join(configErr, err)
	}
	m.mu.Unlock()
	if changeConfig {
		m.emit(protocol.TimelineEvent{Type: protocol.EventStatusChange, SessionID: id, Status: summary.Status, Title: summary.Title})
	}
	if configErr != nil {
		return protocol.SessionSummary{}, configErr
	}
	if input.ApprovalPolicy != nil && *input.ApprovalPolicy == protocol.ApprovalAuto {
		m.autoResolve(id)
	}
	if !changeConfig {
		m.emit(protocol.TimelineEvent{Type: protocol.EventStatusChange, SessionID: id, Status: summary.Status, Title: summary.Title})
	}
	return summary, nil
}

func option(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func (m *Manager) SetApprovalPolicy(id string, policy protocol.ApprovalPolicy) (protocol.SessionSummary, error) {
	return m.Update(m.ctx, id, protocol.SessionUpdate{ApprovalPolicy: &policy})
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	session, err := m.find(id)
	if err != nil {
		return err
	}
	session.op.Lock()
	defer session.op.Unlock()
	_, active, err := m.sessionState(session)
	if err != nil {
		return err
	}
	if active != nil {
		return ErrBusy
	}
	if session.loaded != nil && session.loaded.alive() {
		if err := session.loaded.call(ctx, "session/close", sessionRef{id}, nil); err != nil {
			return err
		}
	}
	session.loaded = nil
	m.mu.Lock()
	delete(m.sessions, id)
	if err := m.saveLocked(); err != nil {
		m.sessions[id] = session
		m.mu.Unlock()
		return err
	}
	delete(m.commands, id)
	m.mu.Unlock()
	m.InvalidateDiscovery()
	m.emit(protocol.TimelineEvent{Type: protocol.EventStatusChange, SessionID: id, Status: protocol.StatusDeleted})
	return nil
}

func (m *Manager) saveLocked() error {
	if m.config.StatePath == "" {
		return nil
	}
	items := make([]storedSession, 0, len(m.sessions))
	for _, session := range m.sessions {
		items = append(items, session.storedSession)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Summary.ID < items[j].Summary.ID })
	dir := filepath.Dir(m.config.StatePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".acp-sessions-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(items); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), m.config.StatePath)
}

func (m *Manager) log(message string, args ...any) {
	if m.config.Stderr != nil {
		fmt.Fprintf(m.config.Stderr, message+"\n", args...)
	}
}
