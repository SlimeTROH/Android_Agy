package acp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
	"github.com/androidagy/androidagy/internal/bridge/usage"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const liveUsageInterval = time.Second

type acpUsage struct {
	InputTokens       *int64 `json:"inputTokens,omitempty"`
	OutputTokens      *int64 `json:"outputTokens,omitempty"`
	CachedReadTokens  *int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens *int64 `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     *int64 `json:"thoughtTokens,omitempty"`
	TotalTokens       *int64 `json:"totalTokens,omitempty"`
}

func (u acpUsage) report() usage.ReportedTokens {
	return usage.ReportedTokens{
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CachedReadTokens: u.CachedReadTokens, CachedWriteTokens: u.CachedWriteTokens,
		ThoughtTokens: u.ThoughtTokens, TotalTokens: u.TotalTokens,
	}
}

func (u acpUsage) hasCounts() bool {
	return u.InputTokens != nil || u.OutputTokens != nil || u.CachedReadTokens != nil ||
		u.CachedWriteTokens != nil || u.ThoughtTokens != nil || u.TotalTokens != nil
}

// turnUsage is accessed under Manager.mu. Character progress is tracked solely
// to gate streaming updates, since ACP text chunks do not report token counts.
type turnUsage struct {
	started      time.Time
	firstChunk   time.Time
	lastUpdate   time.Time
	outputChars  int
	thoughtChars int
	contextUsed  *int64
	window       int64
	counts       acpUsage
	latest       *protocol.UsageMetrics
	number       int
	promptHash   string
}

func (m *Manager) trackChunk(id string, kind protocol.EventType, value string) {
	if value == "" || (kind != protocol.EventTextDelta && kind != protocol.EventThoughtDelta) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil && s.turn != nil {
		if s.turn.firstChunk.IsZero() {
			s.turn.firstChunk = time.Now()
		}
		if kind == protocol.EventTextDelta {
			s.turn.outputChars += utf8.RuneCountInString(value)
		} else {
			s.turn.thoughtChars += utf8.RuneCountInString(value)
		}
	}
}

func (m *Manager) trackUsage(id string, used, size *int64, reported *acpUsage) {
	m.mu.Lock()
	if s := m.sessions[id]; s != nil && s.turn != nil {
		turn := s.turn
		if used != nil && *used >= 0 {
			turn.contextUsed = used
		}
		if size != nil && *size > 0 {
			turn.window = *size
		}
		if reported != nil && reported.hasCounts() {
			turn.counts = *reported
		}
	}
	m.mu.Unlock()
	m.emitLiveUsage(id, time.Now())
}

func (m *Manager) watchUsage(id string, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(liveUsageInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-ticker.C:
			m.emitLiveUsage(id, now)
		}
	}
}

func (m *Manager) emitLiveUsage(id string, now time.Time) {
	m.mu.Lock()
	s := m.sessions[id]
	if s == nil || s.turn == nil || now.Sub(s.turn.lastUpdate) < liveUsageInterval {
		m.mu.Unlock()
		return
	}
	t := s.turn
	streaming := !t.firstChunk.IsZero() && t.outputChars+t.thoughtChars > 0
	if !streaming && t.contextUsed == nil && t.window == 0 && !t.counts.hasCounts() {
		m.mu.Unlock()
		return
	}
	elapsed := max(0, now.Sub(t.started))
	metrics := usage.Measure(t.counts.report(), elapsed)
	if metrics == nil {
		if t.contextUsed == nil && t.window == 0 {
			m.mu.Unlock()
			return
		}
		metrics = &protocol.UsageMetrics{}
	}
	if t.contextUsed != nil {
		metrics.ContextTokens = *t.contextUsed
	}
	metrics.ContextWindow = t.window
	if elapsed < 500*time.Millisecond {
		metrics.TokensPerSecond = nil
	}
	t.lastUpdate = now
	t.latest = metrics
	event := protocol.TimelineEvent{Type: protocol.EventUsageUpdate, SessionID: id, Status: protocol.StatusRunning,
		Usage: metrics, InputTokens: t.counts.InputTokens, OutputTokens: t.counts.OutputTokens}
	m.mu.Unlock()
	m.emit(event)
}

// A receipt stores measured usage and its native user-message identity, with
// no copy of the prompt. ACP load replays messages without final usage today.
type usageReceipt struct {
	Turn       int                    `json:"turn"`
	PromptHash string                 `json:"promptHash"`
	Footer     protocol.TimelineEvent `json:"footer"`
}

func promptHash(text string) string {
	hash := sha256.Sum256([]byte(text))
	return hex.EncodeToString(hash[:])
}

func userPromptHash(event protocol.TimelineEvent) string {
	if event.Type != protocol.EventUserMessage {
		return ""
	}
	var data protocol.UserMessageData
	if event.Data != nil {
		_ = json.Unmarshal(event.Data, &data)
	}
	if event.Text == "" && len(data.Attachments) == 0 {
		return ""
	}
	return promptHash(engineprompt.WithAttachments(event.Text, data.Attachments))
}

func restoreUsageFooters(history []protocol.TimelineEvent, nativeTurns int, receipts []usageReceipt) []protocol.TimelineEvent {
	if len(receipts) == 0 {
		return history
	}
	turn := nativeTurns
	for _, event := range history {
		if userPromptHash(event) != "" {
			turn--
		}
	}
	byTurn := make(map[int]usageReceipt, len(receipts))
	for _, receipt := range receipts {
		byTurn[receipt.Turn] = receipt
	}
	result := make([]protocol.TimelineEvent, 0, len(history)+len(receipts))
	var footer *protocol.TimelineEvent
	for _, event := range history {
		if hash := userPromptHash(event); hash != "" {
			if footer != nil {
				result = append(result, *footer)
			}
			turn++
			footer = nil
			if receipt, ok := byTurn[turn]; ok && receipt.PromptHash == hash {
				footer = &receipt.Footer
			}
		}
		result = append(result, event)
	}
	if footer != nil {
		result = append(result, *footer)
	}
	return result[max(0, len(result)-historyCapacity):]
}
