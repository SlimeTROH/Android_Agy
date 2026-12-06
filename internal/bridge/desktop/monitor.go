package desktop

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	monitorInterval         = 250 * time.Millisecond
	interactionPollInterval = 500 * time.Millisecond
)

type watchedSession struct {
	path                string
	runState            string
	mode                string
	title               string
	stateTime           time.Time
	tail                transcriptTail
	lastErr             string
	timing              turnObservation
	usageSeen           bool
	draining            bool
	hasStepIndex        bool
	maxStepIndex        int64
	terminalOutcome     string
	runStartedAt        time.Time
	lastInteractionPoll time.Time
	interactionIDs      map[string]struct{}
	queuedMessages      map[[32]byte]struct{}
}

type monitor struct {
	client   *Client
	emit     func(protocol.TimelineEvent)
	publish  func(protocol.SessionSummary)
	suppress func(string, bool) bool
	ready    bool
	watching map[string]*watchedSession
}

// Monitor publishes appended transcript steps and Desktop run-state changes
// until the context is canceled. Existing history is available through History.
func (c *Client) Monitor(ctx context.Context, emit func(protocol.TimelineEvent), publish func(protocol.SessionSummary), suppress ...func(string, bool) bool) {
	watcher := monitor{client: c, emit: emit, publish: publish, watching: make(map[string]*watchedSession)}
	if len(suppress) > 0 {
		watcher.suppress = suppress[0]
	}
	ticker := time.NewTicker(monitorInterval)
	defer ticker.Stop()
	for {
		watcher.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *monitor) poll(ctx context.Context) {
	poll, cancel := context.WithTimeout(ctx, 4*time.Second)
	conversations, err := m.client.list(poll)
	cancel()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		for id, watched := range m.watching {
			if !m.drain(id, true, watched) {
				m.read(ctx, id, watched)
			}
		}
		return
	}
	current := make(map[string]*watchedSession, len(conversations))
	for _, item := range conversations {
		if ctx.Err() != nil {
			return
		}
		summary := item.summary()
		watched := m.watching[item.ID]
		if watched == nil {
			path, err := m.client.transcriptPath(item.ID)
			if err != nil {
				continue
			}
			watched = &watchedSession{path: path}
			if !m.ready {
				watched.runState = item.State.RunState
				watched.mode, watched.title = summary.Mode, summary.Title
				if watched.runState == "RUN_STATE_RUNNING" {
					watched.runStartedAt = item.State.UpdateTime
				}
				m.reportError(item.ID, watched, watched.tail.seekExisting(path))
			}
		}
		current[item.ID] = watched
		watched.stateTime = item.State.UpdateTime
		if m.drain(item.ID, item.State.RunState == "RUN_STATE_RUNNING", watched) {
			watched.runState = item.State.RunState
			m.clearInteractions(item.ID, watched)
			continue
		}
		if item.State.RunState == "RUN_STATE_RUNNING" && item.State.RunState != watched.runState {
			m.changeState(ctx, item, watched)
		}
		m.read(ctx, item.ID, watched)
		if item.State.RunState != watched.runState {
			m.changeState(ctx, item, watched)
		}
		if summary.Mode != watched.mode || summary.Title != watched.title {
			watched.mode, watched.title = summary.Mode, summary.Title
			if m.publish != nil {
				// Annotation edits do not necessarily advance Desktop's run-state timestamp.
				summary.UpdatedAt = time.Now().UTC()
				m.publish(summary)
			}
		}
		if item.State.RunState == "RUN_STATE_RUNNING" {
			m.pollInteractions(ctx, item.ID, watched)
		} else {
			m.clearInteractions(item.ID, watched)
			m.client.takeRunCancellation(item.ID, time.Time{})
		}
	}
	for id, watched := range m.watching {
		if current[id] == nil {
			m.clearInteractions(id, watched)
			m.client.takeRunCancellation(id, time.Time{})
		}
	}
	m.watching = current
	m.ready = true
}

func (m *monitor) pollInteractions(ctx context.Context, id string, watched *watchedSession) {
	now := time.Now()
	if now.Sub(watched.lastInteractionPoll) < interactionPollInterval {
		return
	}
	watched.lastInteractionPoll = now
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	events, err := m.client.PendingInteractions(read, id)
	if err != nil {
		// A failed snapshot does not show that any of the pending prompts were answered.
		return
	}
	current := make(map[string]struct{}, len(events))
	for _, event := range events {
		if event.Type == protocol.EventUserMessage && event.Status == "queued" {
			step := int64(-1)
			if event.Timestamp.IsZero() && event.StepIndex != nil {
				step = *event.StepIndex
			}
			key := sha256.Sum256(fmt.Appendf(nil, "%d|%s|%s|%s", step, event.Timestamp, event.Text, event.Data))
			if _, seen := watched.queuedMessages[key]; !seen {
				if watched.queuedMessages == nil {
					watched.queuedMessages = make(map[[32]byte]struct{})
				}
				watched.queuedMessages[key] = struct{}{}
				m.emit(event)
			}
			continue
		}
		current[event.PermissionID] = struct{}{}
	}
	for permissionID := range watched.interactionIDs {
		if _, waiting := current[permissionID]; !waiting {
			m.emit(m.client.interactionResolution(id, permissionID))
		}
	}
	for _, event := range events {
		if _, observed := watched.interactionIDs[event.PermissionID]; !observed && event.Type == protocol.EventPermissionRequest {
			m.emit(event)
		}
	}
	watched.interactionIDs = current
}

func (m *monitor) clearInteractions(id string, watched *watchedSession) {
	for permissionID := range watched.interactionIDs {
		m.emit(m.client.interactionResolution(id, permissionID))
	}
	watched.interactionIDs = nil
	watched.queuedMessages = nil
	watched.lastInteractionPoll = time.Time{}
	m.client.pendingInteractions.Delete(id)
}

func (m *monitor) drain(id string, desktopRunning bool, watched *watchedSession) bool {
	owned := m.suppress != nil && m.suppress(id, desktopRunning)
	if !owned && !watched.draining {
		return false
	}
	err := watched.tail.skipExisting(watched.path)
	watched.draining = err != nil
	watched.timing = turnObservation{}
	watched.usageSeen = false
	if !owned {
		m.reportError(id, watched, err)
	}
	return true
}

func (m *monitor) changeState(ctx context.Context, item conversation, watched *watchedSession) {
	finished := watched.runState == "RUN_STATE_RUNNING" && item.State.RunState == "RUN_STATE_IDLE"
	data := map[string]string{"previousRunState": watched.runState, "runState": item.State.RunState}
	status := item.summary().Status
	if finished {
		if m.client.takeRunCancellation(item.ID, watched.runStartedAt) || watched.terminalOutcome == "cancelled" {
			data["stopReason"] = "cancelled"
		} else if watched.terminalOutcome == "error" {
			status = protocol.StatusError
		}
	}
	event := protocol.TimelineEvent{
		Type: protocol.EventStatusChange, SessionID: item.ID, Engine: protocol.EngineDesktop,
		Timestamp: item.State.UpdateTime, Status: status, Data: protocol.JSON(data),
	}
	m.emit(event)
	if item.State.RunState == "RUN_STATE_RUNNING" {
		watched.timing = turnObservation{started: time.Now()}
		watched.runStartedAt = item.State.UpdateTime
		watched.usageSeen = false
		watched.terminalOutcome = ""
	}
	if finished {
		event.Type = protocol.EventDone
		var snapshot *protocol.SessionUsage
		if watched.usageSeen {
			watched.timing.ended = time.Now()
			model, name, totals, measured := m.client.readUsage(ctx, item.ID, false, &watched.timing)
			event.Model, event.ModelName, snapshot = model, name, totals
			setEventUsage(&event, measured)
		}
		m.emit(event)
		if snapshot != nil && m.publish != nil {
			m.publish(protocol.SessionSummary{
				ID: item.ID, Engine: protocol.EngineDesktop, Model: event.Model, ModelName: event.ModelName,
				Status: event.Status, UpdatedAt: event.Timestamp, Usage: snapshot,
			})
		}
		watched.timing = turnObservation{}
		watched.usageSeen = false
		watched.terminalOutcome = ""
		watched.runStartedAt = time.Time{}
	}
	watched.runState = item.State.RunState
}

func (m *monitor) read(ctx context.Context, id string, watched *watchedSession) {
	var latest *transcriptStep
	err := watched.tail.read(watched.path, func() {
		watched.timing = turnObservation{}
		watched.usageSeen = false
	}, func(line []byte) error {
		step, present, err := decodeTranscriptStep(line)
		if err != nil {
			m.reportError(id, watched, err)
		}
		if !present {
			return nil
		}
		if step.Index != nil {
			if watched.hasStepIndex && *step.Index <= watched.maxStepIndex {
				return nil
			}
			watched.hasStepIndex, watched.maxStepIndex = true, *step.Index
		}
		if step.Type == "USER_INPUT" && !watched.timing.started.IsZero() {
			watched.timing.index = step.Index
		}
		switch step.Type {
		case "USER_INPUT":
			watched.usageSeen = false
			watched.terminalOutcome = ""
			if watched.runState == "RUN_STATE_RUNNING" && !step.CreatedAt.IsZero() &&
				(watched.runStartedAt.IsZero() || step.CreatedAt.Before(watched.runStartedAt)) {
				watched.runStartedAt = step.CreatedAt
			}
		case "ERROR_MESSAGE":
			watched.terminalOutcome = "error"
		case "PLANNER_RESPONSE":
			switch step.Status {
			case "CANCELED", "CANCELLED":
				watched.terminalOutcome = "cancelled"
			case "ERROR":
				watched.terminalOutcome = "error"
			case "DONE":
				watched.terminalOutcome = ""
			}
		}
		for _, event := range step.events(id) {
			if event.Usage != nil {
				copy := step
				latest = &copy
				if watched.runState == "RUN_STATE_RUNNING" {
					watched.usageSeen = true
				}
			}
			m.emit(event)
		}
		return nil
	})
	m.reportError(id, watched, err)
	if latest != nil {
		active := watched.runState == "RUN_STATE_RUNNING"
		model, name, snapshot, measured := m.client.readUsage(ctx, id, active, &watched.timing)
		if measured != nil {
			stamp := latest.CreatedAt
			if watched.stateTime.After(stamp) {
				stamp = watched.stateTime
			}
			event := protocol.TimelineEvent{
				Type: protocol.EventUsageUpdate, SessionID: id, Engine: protocol.EngineDesktop,
				Timestamp: stamp, StepIndex: latest.Index, Model: model, ModelName: name,
			}
			setEventUsage(&event, measured)
			m.emit(event)
			if active && m.publish != nil {
				m.publish(protocol.SessionSummary{
					ID: id, Engine: protocol.EngineDesktop, Model: model, ModelName: name,
					Status: protocol.StatusRunning, UpdatedAt: stamp, Usage: snapshot,
				})
			}
		}
	}
}

func setEventUsage(event *protocol.TimelineEvent, measured *protocol.UsageMetrics) {
	event.Usage = measured
	if measured != nil {
		if measured.InputTokens > 0 {
			event.InputTokens = &measured.InputTokens
		}
		if measured.OutputTokens > 0 {
			event.OutputTokens = &measured.OutputTokens
		}
	}
}

func (m *monitor) reportError(id string, watched *watchedSession, err error) {
	if err == nil {
		watched.lastErr = ""
		return
	}
	if watched.lastErr != err.Error() {
		m.emit(protocol.TimelineEvent{
			Type: protocol.EventError, SessionID: id, Engine: protocol.EngineDesktop, Timestamp: time.Now(),
			Text: err.Error(), ErrorCode: protocol.CodeInternal,
		})
		watched.lastErr = err.Error()
	}
}
