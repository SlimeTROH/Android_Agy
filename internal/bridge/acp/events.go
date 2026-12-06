package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
	"github.com/androidagy/androidagy/internal/bridge/usage"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type promptContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

func (m *Manager) Send(ctx context.Context, id, text string) error {
	return m.SendWithAttachments(ctx, id, text, nil)
}

// SendWithAttachments submits a turn using files already downloaded to the PC.
func (m *Manager) SendWithAttachments(ctx context.Context, id, text string, attachments []protocol.AttachmentRef) error {
	if strings.TrimSpace(text) == "" && len(attachments) == 0 {
		return fmt.Errorf("%w: prompt text and attachments are empty", ErrInvalidInput)
	}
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
	client, err := m.load(ctx, session)
	if err != nil {
		return err
	}
	prompt, err := promptFor(text, attachments, client.promptImages)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if err := m.ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.turns.Add(1)
	session.active = client
	session.nativeTurns++
	session.turn = &turnUsage{started: time.Now(), number: session.nativeTurns, promptHash: promptHash(prompt[len(prompt)-1].Text)}
	session.Summary.Status = protocol.StatusRunning
	session.Summary.UpdatedAt = time.Now().UTC()
	m.mu.Unlock()
	m.emit(protocol.TimelineEvent{Type: protocol.EventStatusChange, SessionID: id, Status: protocol.StatusRunning})
	message := protocol.TimelineEvent{Type: protocol.EventUserMessage, SessionID: id, Text: text}
	if len(attachments) != 0 {
		message.Data = protocol.JSON(protocol.UserMessageData{Attachments: attachments})
	}
	m.emit(message)
	started := make(chan error, 1)
	go m.prompt(client, session, prompt, started)
	return <-started
}

func promptFor(text string, attachments []protocol.AttachmentRef, nativeImages bool) ([]promptContent, error) {
	prompt := make([]promptContent, 0, len(attachments)+1)
	if nativeImages {
		for _, attachment := range attachments {
			image, err := engineprompt.InlineImage(attachment, engineprompt.MaxInlineImageBytes)
			if err != nil {
				return nil, err
			}
			if len(image) != 0 {
				prompt = append(prompt, promptContent{Type: "image", MimeType: attachment.MimeType, Data: image})
			}
		}
	}
	return append(prompt, promptContent{Type: "text", Text: engineprompt.WithAttachments(text, attachments)}), nil
}

func (m *Manager) prompt(client *rpcClient, session *session, prompt []promptContent, started chan<- error) {
	defer m.turns.Done()
	var result struct {
		StopReason string    `json:"stopReason"`
		Usage      *acpUsage `json:"usage,omitempty"`
	}
	params := struct {
		SessionID string          `json:"sessionId"`
		Prompt    []promptContent `json:"prompt"`
	}{SessionID: session.id, Prompt: prompt}
	stopUsage, usageDone := make(chan struct{}), make(chan struct{})
	go m.watchUsage(session.id, stopUsage, usageDone)
	var writeErr error
	err := client.callStarted(m.ctx, "session/prompt", params, &result, func(err error) {
		writeErr = err
		started <- err
	})
	completed := time.Now()
	close(stopUsage)
	<-usageDone
	m.cancelPermissions(session.id, "turn_finished")
	status := protocol.StatusIdle
	if err != nil {
		status = protocol.StatusError
	}
	session.op.Lock()
	defer session.op.Unlock()
	m.mu.Lock()
	turn := session.turn
	session.turn = nil
	session.active = nil
	session.cancelling = false
	session.Summary.Status = status
	session.Summary.UpdatedAt = completed.UTC()
	done := protocol.TimelineEvent{Type: protocol.EventDone, SessionID: session.id, Engine: protocol.EngineACP,
		Timestamp: completed.UTC(), Status: status, Data: mustJSON(result)}
	if writeErr != nil {
		session.nativeTurns--
	}
	if result.Usage != nil && result.Usage.hasCounts() {
		done.InputTokens, done.OutputTokens = result.Usage.InputTokens, result.Usage.OutputTokens
		done.Usage = usage.Measure(result.Usage.report(), completed.Sub(turn.started))
	}
	if done.Usage == nil && turn.latest != nil {
		// A streaming snapshot can contain elapsed time alone.
		latest := *turn.latest
		if latest != (protocol.UsageMetrics{DurationMs: latest.DurationMs}) {
			done.Usage = &latest
		}
	}
	hasContext := turn.contextUsed != nil && *turn.contextUsed > 0
	if done.Usage == nil && (hasContext || turn.window > 0) {
		done.Usage = &protocol.UsageMetrics{DurationMs: completed.Sub(turn.started).Milliseconds()}
	}
	if done.Usage != nil {
		done.Usage.ContextWindow = turn.window
		if hasContext {
			done.Usage.ContextTokens = *turn.contextUsed
		} else if done.Usage.ContextTokens == 0 && turn.latest != nil && turn.latest.ContextTokens > 0 {
			done.Usage.ContextTokens = turn.latest.ContextTokens
		}
		session.Summary.Usage = usage.Accumulate(session.Summary.Usage, done.Usage)
		if len(session.UsageHistory) == historyCapacity/2 {
			copy(session.UsageHistory, session.UsageHistory[1:])
			session.UsageHistory = session.UsageHistory[:len(session.UsageHistory)-1]
		}
		session.UsageHistory = append(session.UsageHistory, usageReceipt{Turn: turn.number, PromptHash: turn.promptHash, Footer: done})
	}
	saveErr := m.saveLocked()
	m.mu.Unlock()
	if saveErr != nil {
		m.log("persist ACP prompt state: %v", saveErr)
	}
	if err != nil {
		m.emit(protocol.TimelineEvent{Type: protocol.EventError, SessionID: session.id, Text: err.Error(), ErrorCode: protocol.CodeUnavailable})
	}
	m.emit(protocol.TimelineEvent{Type: protocol.EventStatusChange, SessionID: session.id, Status: status, Timestamp: completed.UTC()})
	m.emit(done)
}

func (m *Manager) Cancel(ctx context.Context, id string) error {
	session, err := m.find(id)
	if err != nil {
		return err
	}
	session.op.Lock()
	defer session.op.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, active, err := m.sessionState(session)
	if err != nil || active == nil {
		return err
	}
	m.mu.Lock()
	session.cancelling = true
	m.mu.Unlock()
	err = active.notify("session/cancel", sessionRef{id})
	m.cancelPermissions(id, "turn_cancelled")
	return err
}

type sessionUpdate struct {
	Kind       string          `json:"sessionUpdate"`
	Title      string          `json:"title"`
	Status     string          `json:"status"`
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	ToolKind   string          `json:"kind"`
	RawInput   json.RawMessage `json:"rawInput"`
	Args       json.RawMessage `json:"args"`
	Arguments  json.RawMessage `json:"arguments"`
	Content    json.RawMessage `json:"content"`
	Entries    []struct {
		Content string `json:"content"`
		Title   string `json:"title"`
		Status  string `json:"status"`
	} `json:"entries"`
	ConfigOptions []configOption `json:"configOptions"`
	Used          *int64         `json:"used"`
	Size          *int64         `json:"size"`
	Usage         *acpUsage      `json:"usage"`
	acpUsage
	AvailableCommands []availableCommand `json:"availableCommands"`
}

type availableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       struct {
		Hint string `json:"hint"`
	} `json:"input"`
}

func (m *Manager) AvailableCommands(id string) []protocol.CommandInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]protocol.CommandInfo(nil), m.commands[id]...)
}

func (m *Manager) handleFrame(client *rpcClient, message rpcMessage) {
	switch message.Method {
	case "session/update":
		var params struct {
			SessionID string          `json:"sessionId"`
			Update    json.RawMessage `json:"update"`
		}
		if err := json.Unmarshal(message.Params, &params); err != nil {
			m.log("decode ACP session update: %v", err)
			return
		}
		m.handleUpdate(params.SessionID, params.Update)
	case "session/request_permission":
		m.handlePermission(client, message)
	default:
		if len(message.ID) != 0 {
			if err := client.reject(message.ID, -32601, "Client capability is not available"); err != nil {
				m.log("reject unsupported ACP method: %v", err)
			}
		}
	}
}

func (m *Manager) handleUpdate(id string, raw json.RawMessage) {
	var update sessionUpdate
	if err := json.Unmarshal(raw, &update); err != nil {
		m.log("decode ACP update payload: %v", err)
		return
	}
	event := protocol.TimelineEvent{SessionID: id}
	if update.Usage != nil {
		m.trackUsage(id, update.Used, update.Size, update.Usage)
	}
	switch update.Kind {
	case "available_commands_update":
		commands := make([]protocol.CommandInfo, 0, len(update.AvailableCommands))
		for _, command := range update.AvailableCommands {
			commands = append(commands, protocol.CommandInfo{
				Name: command.Name, Description: command.Description, ArgumentHint: command.Input.Hint,
			})
		}
		m.mu.Lock()
		// ACP can announce the commands before session/new returns its ID.
		m.commands[id] = commands
		m.mu.Unlock()
	case "usage_update":
		if update.Usage == nil {
			m.trackUsage(id, update.Used, update.Size, &update.acpUsage)
		}
	case "user_message_chunk", "agent_thought_chunk", "agent_message_chunk":
		if !m.acceptsTranscript(id) {
			return
		}
		event.Type = map[string]protocol.EventType{
			"user_message_chunk":  protocol.EventUserMessage,
			"agent_thought_chunk": protocol.EventThoughtDelta,
			"agent_message_chunk": protocol.EventTextDelta,
		}[update.Kind]
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(update.Content, &content); err != nil {
			m.log("decode ACP prompt chunk: %v", err)
			return
		}
		if content.Type == "text" {
			event.Text = content.Text
			event = engineprompt.RestoreAttachments(event)
			m.trackChunk(id, event.Type, event.Text)
		} else {
			event.Data = update.Content
		}
		m.emit(event)
	case "plan":
		if !m.acceptsTranscript(id) || update.Entries == nil {
			return
		}
		steps := make([]protocol.PlanStep, 0, len(update.Entries))
		for _, entry := range update.Entries {
			title := entry.Content
			if strings.TrimSpace(title) == "" {
				title = entry.Title
			}
			steps = append(steps, protocol.PlanStep{Title: title, Status: entry.Status})
		}
		m.emitPlan(id, "", protocol.NewPlanData(steps))
	case "tool_call", "tool_call_update":
		if !m.acceptsTranscript(id) {
			return
		}
		previousPlan := update.Kind == "tool_call_update" && m.isPlanToolCall(id, update.ToolCallID)
		if update.Title == "update_steps" || update.Name == "update_steps" || previousPlan {
			for _, args := range []json.RawMessage{update.RawInput, update.Args, update.Arguments} {
				if plan, ok := protocol.ParsePlanUpdateArgs(args); ok {
					m.emitPlan(id, update.ToolCallID, plan)
					return
				}
			}
			if previousPlan {
				// The checklist already represents this tool call. Status-only
				// acknowledgments contain no new snapshot for the timeline.
				return
			}
		}
		event.Type = protocol.EventToolCall
		if update.Kind == "tool_call_update" {
			event.Type = protocol.EventToolUpdate
		}
		event.ToolCallID, event.Title, event.Status, event.Data = update.ToolCallID, update.Title, update.Status, raw
		m.emit(event)
		m.emitDiffs(id, update)
	case "session_info_update":
		if update.Title == "" {
			return
		}
		m.mu.Lock()
		session := m.sessions[id]
		if session != nil && !session.loading && !session.ManualTitle && session.Summary.Title != update.Title {
			session.Summary.Title = update.Title
			session.Summary.UpdatedAt = time.Now().UTC()
			event.Type, event.Title, event.Status = protocol.EventStatusChange, update.Title, session.Summary.Status
			if err := m.saveLocked(); err != nil {
				m.log("persist ACP session title: %v", err)
			}
		}
		m.mu.Unlock()
		if event.Type != "" {
			m.emit(event)
		}
	}
}

func (m *Manager) emitPlan(id, toolCallID string, plan protocol.PlanData) {
	m.emit(protocol.TimelineEvent{
		Type: protocol.EventPlanUpdate, SessionID: id, ToolCallID: toolCallID,
		Title: "任务列表", Status: plan.Status(), Data: protocol.JSON(plan),
	})
}

func (m *Manager) isPlanToolCall(id, toolCallID string) bool {
	if toolCallID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if session := m.sessions[id]; session != nil {
		for i := len(session.history) - 1; i >= 0; i-- {
			event := session.history[i]
			if event.ToolCallID == toolCallID && event.Type == protocol.EventPlanUpdate {
				return true
			}
		}
	}
	return false
}

func (m *Manager) acceptsTranscript(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[id]
	return session != nil && (session.loading || session.active != nil)
}

func (m *Manager) emitDiffs(id string, update sessionUpdate) {
	var contents []json.RawMessage
	if len(update.Content) == 0 || json.Unmarshal(update.Content, &contents) != nil {
		return
	}
	for _, raw := range contents {
		var content struct {
			Type string `json:"type"`
			Path string `json:"path"`
		}
		if json.Unmarshal(raw, &content) == nil && content.Type == "diff" {
			m.emit(protocol.TimelineEvent{
				Type: protocol.EventDiff, SessionID: id, ToolCallID: update.ToolCallID,
				Title: content.Path, Status: update.Status, Data: raw,
			})
		}
	}
}

func (m *Manager) emit(event protocol.TimelineEvent) {
	event.Engine = protocol.EngineACP
	m.mu.Lock()
	session := m.sessions[event.SessionID]
	if event.Timestamp.IsZero() && (session == nil || !session.loading) {
		event.Timestamp = time.Now().UTC()
	}
	suppressed := session == nil && event.Status != protocol.StatusDeleted
	if session != nil {
		if event.Type != protocol.EventUsageUpdate {
			if len(session.history) == historyCapacity {
				copy(session.history, session.history[1:])
				session.history[len(session.history)-1] = event
			} else {
				session.history = append(session.history, event)
			}
		}
		if session.loading && userPromptHash(event) != "" {
			session.nativeTurns++
		}
		suppressed = session.loading || (event.Type == protocol.EventUsageUpdate && session.turn == nil)
	}
	m.mu.Unlock()
	if !suppressed && m.config.Emit != nil {
		m.config.Emit(event)
	}
}
