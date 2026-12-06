package desktop

import (
	"context"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const monitorInterval = 250 * time.Millisecond

type watchedSession struct {
	path         string
	runState     string
	stateTime    time.Time
	tail         transcriptTail
	lastErr      string
	timing       turnObservation
	usageSeen    bool
	draining     bool
	hasStepIndex bool
	maxStepIndex int64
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
		watched := m.watching[item.ID]
		if watched == nil {
			path, err := m.client.transcriptPath(item.ID)
			if err != nil {
				continue
			}
			watched = &watchedSession{path: path}
			if !m.ready {
				watched.runState = item.State.RunState
				m.reportError(item.ID, watched, watched.tail.seekExisting(path))
			}
		}
		current[item.ID] = watched
		watched.stateTime = item.State.UpdateTime
		if m.drain(item.ID, item.State.RunState == "RUN_STATE_RUNNING", watched) {
			watched.runState = item.State.RunState
			continue
		}
		if item.State.RunState == "RUN_STATE_RUNNING" && item.State.RunState != watched.runState {
			m.changeState(ctx, item, watched)
		}
		m.read(ctx, item.ID, watched)
		if item.State.RunState != watched.runState {
			m.changeState(ctx, item, watched)
		}
	}
	m.watching = current
	m.ready = true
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
	event := protocol.TimelineEvent{
		Type: protocol.EventStatusChange, SessionID: item.ID, Engine: protocol.EngineDesktop,
		Timestamp: item.State.UpdateTime, Status: item.summary().Status,
		Data: protocol.JSON(map[string]string{"previousRunState": watched.runState, "runState": item.State.RunState}),
	}
	m.emit(event)
	if item.State.RunState == "RUN_STATE_RUNNING" {
		watched.timing = turnObservation{started: time.Now()}
		watched.usageSeen = false
	}
	if watched.runState == "RUN_STATE_RUNNING" && item.State.RunState == "RUN_STATE_IDLE" {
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
		if step.Type == "USER_INPUT" {
			watched.usageSeen = false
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
		model, name, _, measured := m.client.readUsage(ctx, id, active, &watched.timing)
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
