package acp

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const permissionTimeout = 2 * time.Minute

type permissionOption struct {
	ID   string `json:"optionId"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type permissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  json.RawMessage    `json:"toolCall"`
	Options   []permissionOption `json:"options"`
}

type pendingPermission struct {
	id      string
	rpcID   json.RawMessage
	client  *rpcClient
	request permissionRequest
	tool    sessionUpdate
	key     string
	timer   *time.Timer
}

func (m *Manager) handlePermission(client *rpcClient, message rpcMessage) {
	var request permissionRequest
	if len(message.ID) == 0 {
		return
	}
	if err := json.Unmarshal(message.Params, &request); err != nil || request.SessionID == "" {
		client.reject(message.ID, -32602, "Invalid permission request")
		return
	}
	pending := &pendingPermission{
		id: rand.Text(), rpcID: message.ID, client: client, request: request,
	}
	if err := json.Unmarshal(request.ToolCall, &pending.tool); err != nil {
		client.reject(message.ID, -32602, "Invalid permission tool call")
		return
	}
	pending.key = approvalKey(pending.tool)
	id := request.SessionID
	m.mu.Lock()
	session := m.sessions[id]
	if session == nil || session.active != client || session.cancelling {
		m.mu.Unlock()
		m.sendDecision(pending, "", "", "turn_inactive")
		return
	}
	policy := session.Summary.ApprovalPolicy
	granted := pending.key != "" && session.grants[pending.key]
	if policy != protocol.ApprovalAuto && !granted {
		m.permissions[pending.id] = pending
		pending.timer = time.AfterFunc(permissionTimeout, func() {
			m.dismiss(pending.id, "expired")
		})
	}
	m.mu.Unlock()
	m.emitDiffs(id, pending.tool)
	switch {
	case policy == protocol.ApprovalAuto:
		m.approveAutomatically(pending, "auto")
	case granted:
		m.approveAutomatically(pending, "allow_session")
	default:
		m.emit(protocol.TimelineEvent{
			Type: protocol.EventPermissionRequest, SessionID: id, PermissionID: pending.id,
			ToolCallID: pending.tool.ToolCallID, Title: pending.tool.Title, Data: mustJSON(request),
		})
	}
}

func approvalKey(tool sessionUpdate) string {
	if len(tool.RawInput) == 0 || (tool.Name == "" && tool.ToolKind == "") {
		return ""
	}
	var input any
	decoder := json.NewDecoder(bytes.NewReader(tool.RawInput))
	decoder.UseNumber()
	if decoder.Decode(&input) != nil || input == nil {
		return ""
	}
	return string(mustJSON([]any{tool.Name, tool.ToolKind, input}))
}

func (p *pendingPermission) option(kind string) string {
	for _, option := range p.request.Options {
		if option.Kind == kind && option.ID != "" {
			return option.ID
		}
	}
	return ""
}

func (m *Manager) Respond(id, permissionID, decision string) error {
	switch decision {
	case protocol.DecisionAllowOnce, protocol.DecisionAllowSession, protocol.DecisionDeny:
	default:
		return fmt.Errorf("%w: invalid permission decision", ErrInvalidInput)
	}
	m.mu.Lock()
	pending := m.permissions[permissionID]
	if pending == nil || pending.request.SessionID != id {
		m.mu.Unlock()
		return ErrPermissionNotFound
	}
	selected := pending.option("allow_once")
	if decision == protocol.DecisionDeny {
		selected = pending.option("reject_once")
	} else if selected == "" {
		m.mu.Unlock()
		return fmt.Errorf("%w: ACP did not offer allow_once", ErrInvalidInput)
	}
	if decision == protocol.DecisionAllowSession && pending.key == "" {
		m.mu.Unlock()
		return fmt.Errorf("%w: ACP did not provide an identifiable tool action", ErrInvalidInput)
	}
	remembered := decision == protocol.DecisionAllowSession
	var previousGrant bool
	if remembered {
		session := m.sessions[id]
		previousGrant = session.grants[pending.key]
		session.grants[pending.key] = true
	}
	m.removePermissionLocked(pending)
	m.mu.Unlock()
	if err := m.sendDecision(pending, selected, decision, "device"); err != nil {
		if remembered && !previousGrant {
			m.mu.Lock()
			if session := m.sessions[id]; session != nil {
				delete(session.grants, pending.key)
			}
			m.mu.Unlock()
		}
		return err
	}
	return nil
}

func (m *Manager) approveAutomatically(pending *pendingPermission, reason string) {
	selected := pending.option("allow_once")
	decision := protocol.DecisionAllowOnce
	if selected == "" {
		decision = protocol.DecisionDeny
		reason = "no_allow_once_option"
	}
	if err := m.sendDecision(pending, selected, decision, reason); err != nil {
		m.log("respond to automatic ACP permission: %v", err)
	}
}

func (m *Manager) sendDecision(pending *pendingPermission, optionID, decision, reason string) error {
	outcome := map[string]string{"outcome": "cancelled"}
	if optionID != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": optionID}
	}
	if decision != "" {
		m.emit(protocol.TimelineEvent{
			Type: protocol.EventPermissionResponse, SessionID: pending.request.SessionID,
			PermissionID: pending.id, ToolCallID: pending.tool.ToolCallID, Decision: decision,
			Data: mustJSON(map[string]string{"reason": reason, "optionId": optionID}),
		})
	}
	return pending.client.respond(pending.rpcID, map[string]any{"outcome": outcome})
}

func (m *Manager) removePermissionLocked(pending *pendingPermission) {
	delete(m.permissions, pending.id)
	pending.timer.Stop()
}

func (m *Manager) dismiss(permissionID, reason string) {
	m.mu.Lock()
	pending := m.permissions[permissionID]
	if pending != nil {
		m.removePermissionLocked(pending)
	}
	m.mu.Unlock()
	if pending != nil {
		if err := m.sendDecision(pending, "", protocol.DecisionDeny, reason); err != nil {
			m.log("dismiss ACP permission: %v", err)
		}
	}
}

func (m *Manager) takePermissions(sessionID string) []*pendingPermission {
	m.mu.Lock()
	defer m.mu.Unlock()
	var requests []*pendingPermission
	for _, pending := range m.permissions {
		if pending.request.SessionID == sessionID {
			m.removePermissionLocked(pending)
			requests = append(requests, pending)
		}
	}
	return requests
}

func (m *Manager) cancelPermissions(id, reason string) {
	for _, pending := range m.takePermissions(id) {
		if err := m.sendDecision(pending, "", protocol.DecisionDeny, reason); err != nil {
			m.log("cancel ACP permission: %v", err)
		}
	}
}

func (m *Manager) autoResolve(id string) {
	for _, pending := range m.takePermissions(id) {
		m.approveAutomatically(pending, "auto")
	}
}
