package acp

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const sessionListTTL = 5 * time.Second

// DiscoverSessions reads the shared conversation index without opening sessions.
func (m *Manager) DiscoverSessions(ctx context.Context) ([]protocol.SessionSummary, error) {
	m.discoveryMu.Lock()
	defer m.discoveryMu.Unlock()
	if time.Since(m.discoveredAt) < sessionListTTL {
		return append([]protocol.SessionSummary(nil), m.discovered...), nil
	}
	client, err := m.client(ctx)
	if err != nil {
		return nil, err
	}
	var sessions []protocol.SessionSummary
	seen := make(map[string]bool)
	for cursor := ""; ; {
		var page struct {
			Sessions []struct {
				ID        string    `json:"sessionId"`
				CWD       string    `json:"cwd"`
				Title     string    `json:"title"`
				UpdatedAt time.Time `json:"updatedAt"`
			} `json:"sessions"`
			NextCursor string `json:"nextCursor"`
		}
		params := struct {
			Cursor string `json:"cursor,omitempty"`
		}{Cursor: cursor}
		if err := client.call(ctx, "session/list", params, &page); err != nil {
			return nil, err
		}
		for _, entry := range page.Sessions {
			if entry.ID != "" {
				summary := protocol.SessionSummary{
					ID: entry.ID, CWD: nativeSessionCWD(entry.CWD), Title: entry.Title, UpdatedAt: entry.UpdatedAt,
					Engine: protocol.EngineACP, Status: protocol.StatusIdle, ApprovalPolicy: protocol.ApprovalAsk,
				}
				populateProject(&summary)
				sessions = append(sessions, summary)
			}
		}
		if page.NextCursor == "" {
			break
		}
		if seen[page.NextCursor] {
			return nil, fmt.Errorf("ACP session/list repeated a page cursor")
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
	m.discovered, m.discoveredAt = sessions, time.Now()
	return append([]protocol.SessionSummary(nil), sessions...), nil
}

func nativeSessionCWD(cwd string) string {
	// On Windows session/list returns local drive paths as escaped URI paths,
	// for example /D:/work/with%20spaces. Ordinary paths and UNC roots are
	// already usable and can contain literal percent characters.
	if runtime.GOOS == "windows" && len(cwd) > 3 && cwd[0] == '/' && cwd[2] == ':' && cwd[3] == '/' {
		if decoded, err := url.PathUnescape(cwd[1:]); err == nil && filepath.IsAbs(decoded) {
			return filepath.FromSlash(decoded)
		}
	}
	return cwd
}

func (m *Manager) DiscoverCWDs(ctx context.Context) (map[string]string, error) {
	sessions, err := m.DiscoverSessions(ctx)
	if err != nil {
		return nil, err
	}
	cwds := make(map[string]string, len(sessions))
	for _, session := range sessions {
		if filepath.IsAbs(session.CWD) {
			cwds[session.ID] = session.CWD
		}
	}
	return cwds, nil
}

func (m *Manager) InvalidateDiscovery() {
	m.discoveryMu.Lock()
	m.discoveredAt = time.Time{}
	m.discoveryMu.Unlock()
}

// EnsureLoaded opens a discovered conversation and remembers its bridge-side
// controls. A new record adopts the native options without setting any of them.
func (m *Manager) EnsureLoaded(ctx context.Context, id, cwd string, hintSummary protocol.SessionSummary) (protocol.SessionSummary, error) {
	var empty protocol.SessionSummary
	if id == "" || strings.ContainsAny(id, "/\\:") || id == "." || id == ".." {
		return empty, fmt.Errorf("%w: invalid session ID", ErrInvalidInput)
	}
	m.mu.Lock()
	s := m.sessions[id]
	newRecord := s == nil
	if newRecord {
		hintSummary.ID, hintSummary.Engine, hintSummary.Status = id, protocol.EngineACP, protocol.StatusIdle
		if !hintSummary.ApprovalPolicy.Valid() {
			hintSummary.ApprovalPolicy = protocol.ApprovalAsk
		}
		// Desktop's recorded usage remains owned by the Desktop adapter.
		hintSummary.Usage = nil
		s = &session{id: id, grants: make(map[string]bool), storedSession: storedSession{
			Summary: hintSummary, Preferences: &sessionPreferences{},
		}}
		s.op.Lock()
		m.sessions[id] = s
	}
	m.mu.Unlock()
	if !newRecord {
		s.op.Lock()
	}
	defer s.op.Unlock()
	loaded := false
	defer func() {
		if newRecord && !loaded {
			m.mu.Lock()
			delete(m.sessions, id)
			delete(m.commands, id)
			m.mu.Unlock()
		}
	}()
	previous, _, err := m.sessionState(s)
	if err != nil {
		return empty, err
	}
	if s.loaded != nil && s.loaded.alive() {
		return m.Get(id)
	}
	if cwd == "" {
		cwd = previous.CWD
	}
	if !filepath.IsAbs(cwd) {
		return empty, fmt.Errorf("%w: session workspace must be absolute", ErrInvalidInput)
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return empty, fmt.Errorf("%w: session workspace is not a directory", ErrInvalidInput)
	}
	m.mu.Lock()
	s.Summary.CWD = filepath.Clean(cwd)
	populateProject(&s.Summary)
	m.mu.Unlock()
	if _, err := m.load(ctx, s); err != nil {
		m.mu.Lock()
		s.Summary = previous
		m.mu.Unlock()
		return empty, err
	}
	m.mu.Lock()
	loadErr := m.saveLocked()
	summary := s.snapshot()
	m.mu.Unlock()
	if loadErr != nil {
		m.closeSession(s.loaded, id)
		s.loaded = nil
		return empty, loadErr
	}
	loaded = true
	return summary, nil
}

func (m *Manager) IsLoaded(id string) bool {
	s, err := m.find(id)
	if err != nil {
		return false
	}
	s.op.Lock()
	defer s.op.Unlock()
	return s.loaded != nil && s.loaded.alive()
}

func (m *Manager) IsRunning(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	return s != nil && s.active != nil
}

func (m *Manager) CachedHistory(id string, limit int) []protocol.TimelineEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil || s.loading {
		return nil
	}
	limit = max(0, min(limit, len(s.history)))
	return append([]protocol.TimelineEvent(nil), s.history[len(s.history)-limit:]...)
}
