package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func transcriptEvents(id string, line []byte) ([]protocol.TimelineEvent, error) {
	step, present, err := decodeTranscriptStep(line)
	if !present || err != nil {
		return nil, err
	}
	return step.events(id), nil
}

func eventTypes(events []protocol.TimelineEvent) []protocol.EventType {
	types := make([]protocol.EventType, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

func assertEventTypes(t *testing.T, events []protocol.TimelineEvent, kinds ...protocol.EventType) {
	t.Helper()
	if got := eventTypes(events); !reflect.DeepEqual(got, kinds) {
		t.Fatalf("event types: got %v, want %v", got, kinds)
	}
}

func TestTranscriptNormalizationAndHistory(t *testing.T) {
	client := New(t.TempDir())
	path, err := client.transcriptPath("session")
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-28T02:40:07Z","content":"你好"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-28T02:40:08Z","model":"model-one","input_tokens":10,"output_tokens":20,"thinking":"considering","content":"done soon","tool_calls":[{"name":"edit_file","args":{"Path":"main.go","Target":"before","Replacement":"after"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","content":"Completed At: 2026-11-28T02:40:09Z"}`,
		`{"step_index":3,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","error":"an error"}`,
		`{"step_index":4,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","content":"internal system message"}`,
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\r\n")+"\r\n"+`{"type":"USER_INPUT","content":"partial`), 0600); err != nil {
		t.Fatal(err)
	}
	events, err := client.History("session", 12)
	if err != nil {
		t.Fatal(err)
	}
	assertEventTypes(t, events, protocol.EventUserMessage, protocol.EventThoughtDelta, protocol.EventTextDelta,
		protocol.EventToolCall, protocol.EventDiff, protocol.EventToolUpdate, protocol.EventError)
	if input := events[0]; input.Text != "你好" || input.StepIndex == nil || *input.StepIndex != 0 || input.Timestamp.IsZero() || input.Source != "USER_EXPLICIT" {
		t.Errorf("unexpected input event: %+v", input)
	}
	if text := events[2]; text.Text != "done soon" || text.Model != "model-one" || *text.InputTokens != 10 || *text.OutputTokens != 20 {
		t.Errorf("unexpected text event: %+v", text)
	}
	if call, diff := events[3], events[4]; call.ToolCallID != "1.0" || call.Status != "completed" || diff.ToolCallID != call.ToolCallID || diff.Status != "pending" || string(diff.Data) != `{"newText":"after","oldText":"before","path":"main.go"}` {
		t.Errorf("unexpected edit events: %+v, %+v", call, diff)
	}
	if events[5].Status != "completed" || events[6].Text != "an error" {
		t.Errorf("unexpected tool and error events: %+v", events[5:])
	}
	last, err := client.History("session", 2)
	if err != nil {
		t.Fatal(err)
	}
	assertEventTypes(t, last, protocol.EventToolUpdate, protocol.EventError)
}

func TestTranscriptToolResultsReconcilePlannerCalls(t *testing.T) {
	client := New(t.TempDir())
	path, err := client.transcriptPath("session")
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"step_index":5,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"},{"name":"list_files"}]}`,
		`{"step_index":6,"type":"GENERIC","status":"ERROR","content":"read failed"}`,
		`{"step_index":7,"type":"GENERIC","status":"DONE","content":"listed files"}`,
		`{"step_index":8,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"inspect"}]}`,
		`{"step_index":9,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"in progress"}]}`,
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	history, err := client.History("session", 10)
	if err != nil {
		t.Fatal(err)
	}
	assertEventTypes(t, history, protocol.EventToolCall, protocol.EventToolCall, protocol.EventToolUpdate,
		protocol.EventError, protocol.EventToolUpdate, protocol.EventToolCall, protocol.EventToolCall)
	if history[0].Status != "failed" || history[1].Status != "completed" || history[5].Status != "completed" || history[6].Status != "pending" {
		t.Fatalf("unexpected tool statuses: %+v", history)
	}
	before := 2 // Both results follow the page cursor.
	page, more, next, err := client.HistoryPage("session", 1, &before)
	if err != nil || len(page) != 1 || page[0].ToolCallID != "5.1" || page[0].Status != "completed" || !more || next == nil || *next != 1 {
		t.Fatalf("tool on preceding page lost its result: %+v, %t, %v, %v", page, more, next, err)
	}
}

func TestTranscriptStepKeepsDistinctToolCalls(t *testing.T) {
	events, err := transcriptEvents("desktop-session", []byte(`{"step_index":7,"type":"PLANNER_RESPONSE","tool_calls":[{"id":"first","name":"read_file"},{"id":"second","name":"read_file"}]}`))
	if err != nil || len(events) != 2 {
		t.Fatalf("tool calls = %+v, %v", events, err)
	}
	if events[0].ToolCallID != "first" || events[0].StepIndex == nil || *events[0].StepIndex != 7 ||
		events[1].ToolCallID != "second" || events[1].StepIndex != nil {
		t.Fatalf("same-step calls must remain distinct: %+v", events)
	}
}

func TestTrajectoryToolFailureKeepsItsTerminalStatus(t *testing.T) {
	for _, status := range []string{"CORTEX_STEP_STATUS_ERROR", "CORTEX_STEP_STATUS_FAILED"} {
		step := trajectoryHistoryStep{Type: "CORTEX_STEP_TYPE_VIEW_FILE", Status: status}
		step.Metadata.ToolCall.ID, step.Metadata.ToolCall.Name = "read-1", "view_file"
		events := step.events("session", 1)
		assertEventTypes(t, events, protocol.EventToolCall)
		if events[0].ToolCallID != "read-1" || events[0].Status != "failed" {
			t.Fatalf("unexpected trajectory tool failure for %s: %+v", status, events)
		}
	}
}

func TestDesktopUpdateStepsPlanSnapshots(t *testing.T) {
	steps := []protocol.PlanStep{
		{Title: "Inspect files", Status: "completed"},
		{Title: "Make changes", Status: "running"},
		{Title: "Check output", Status: "pending"},
		{Title: "Wait for review", Status: "in_progress"},
		{Title: "Record result", Status: "done"},
		{Title: "Run checks", Status: "error"},
		{Title: "Skip fixture", Status: "canceled"},
		{Title: "Skip retry", Status: "cancelled"},
		{Title: "Skip duplicate", Status: "skipped"},
		{Title: "Unexpected result", Status: "failed"},
	}
	wantStatus := []string{"done", "in_progress", "pending", "in_progress", "done", "failed", "skipped", "skipped", "skipped", "failed"}
	for _, format := range []struct {
		name  string
		value any
	}{
		{name: "array", value: steps},
		{name: "encoded array", value: string(protocol.JSON(steps))},
	} {
		t.Run(format.name, func(t *testing.T) {
			args := protocol.JSON(map[string]any{"steps": format.value})
			line := protocol.JSON(map[string]any{
				"step_index": 7,
				"type":       "PLANNER_RESPONSE",
				"tool_calls": []map[string]any{{"id": "plan", "name": "update_steps", "args": args}},
			})
			transcript, err := transcriptEvents("session", line)
			if err != nil {
				t.Fatal(err)
			}
			trajectory := trajectoryHistoryStep{Type: "CORTEX_STEP_TYPE_TOOL_CALL", Status: "CORTEX_STEP_STATUS_DONE"}
			trajectory.Metadata.ToolCall = desktopInteractionTool{ID: "plan", Name: "update_steps", ArgumentsJSON: string(args)}
			for source, events := range map[string][]protocol.TimelineEvent{
				"transcript": transcript,
				"trajectory": trajectory.events("session", 7),
			} {
				t.Run(source, func(t *testing.T) {
					assertEventTypes(t, events, protocol.EventPlanUpdate)
					event := events[0]
					if event.Title != "任务列表" || event.Status != "in_progress" ||
						event.ToolCallID != "plan" || event.StepIndex == nil || *event.StepIndex != 7 {
						t.Fatalf("plan event = %+v", event)
					}
					var plan protocol.PlanData
					if err := json.Unmarshal(event.Data, &plan); err != nil || len(plan.Steps) != len(steps) {
						t.Fatalf("plan data = %+v, error = %v", plan, err)
					}
					for i, step := range plan.Steps {
						if step.Title != steps[i].Title || step.Status != wantStatus[i] {
							t.Errorf("step %d = %+v, want %q / %q", i, step, steps[i].Title, wantStatus[i])
						}
					}
				})
			}
		})
	}
}

func TestDesktopUpdateStepsCompletedPlan(t *testing.T) {
	const line = `{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Complete","status":"completed"},{"title":"Skip","status":"skipped"}]}}]}`
	events, err := transcriptEvents("session", []byte(line))
	if err != nil {
		t.Fatal(err)
	}
	assertEventTypes(t, events, protocol.EventPlanUpdate)
	if events[0].Status != "completed" {
		t.Fatalf("plan status = %q, want completed", events[0].Status)
	}
}

func TestMonitorIncrementalUpdatesAndRunStates(t *testing.T) {
	client := New(t.TempDir())
	var running atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == languageService+"GetCascadeTrajectory" {
			fmt.Fprint(w, `{"trajectory":{"trajectoryId":"observed","steps":[]}}`)
			return
		}
		if r.URL.Path != conversationService+"ListConversations" {
			http.NotFound(w, r)
			return
		}
		state := "RUN_STATE_IDLE"
		if running.Load() {
			state = "RUN_STATE_RUNNING"
		}
		fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation("observed", state, `{}`))
	}))
	defer server.Close()
	writeHub(t, client, "hub_monitor.json", server.URL, os.Getpid(), time.Now())
	path, err := client.transcriptPath("observed")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	historical := []byte(`{"step_index":0,"type":"USER_INPUT","content":"history"}` + "\n")
	newMessage := []byte(`{"step_index":1,"type":"USER_INPUT","content":"你好"}` + "\n")
	// Split the line in the middle of the three-byte UTF-8 character.
	cut := strings.Index(string(newMessage), "你") + 1
	if err := os.WriteFile(path, append(historical, newMessage[:cut]...), 0600); err != nil {
		t.Fatal(err)
	}
	var events []protocol.TimelineEvent
	watcher := monitor{client: client, emit: func(event protocol.TimelineEvent) { events = append(events, event) }, watching: make(map[string]*watchedSession)}
	ctx := context.Background()
	watcher.poll(ctx)
	if len(events) != 0 {
		t.Fatalf("initial snapshot replayed events: %v", eventTypes(events))
	}
	running.Store(true)
	appendTranscript(t, path, newMessage[cut:])
	watcher.poll(ctx)
	assertEventTypes(t, events, protocol.EventStatusChange, protocol.EventUserMessage)
	if events[0].Status != protocol.StatusRunning || events[1].Text != "你好" {
		t.Fatalf("unexpected start events: %+v", events)
	}
	appendTranscript(t, path, []byte("{bad}\n"+`{"step_index":2,"type":"PLANNER_RESPONSE","content":"final"}`+"\n"))
	running.Store(false)
	watcher.poll(ctx)
	watcher.poll(ctx)
	assertEventTypes(t, events, protocol.EventStatusChange, protocol.EventUserMessage, protocol.EventError,
		protocol.EventTextDelta, protocol.EventStatusChange, protocol.EventDone)
	if events[3].Text != "final" || events[4].Status != protocol.StatusIdle || events[5].Status != protocol.StatusIdle {
		t.Fatalf("unexpected completion events: %+v", events)
	}
	if err := os.WriteFile(path, []byte(`{"step_index":3,"type":"USER_INPUT","content":"after truncation"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	watcher.poll(ctx)
	if len(events) != 7 || events[6].Type != protocol.EventUserMessage || events[6].Text != "after truncation" {
		t.Fatalf("unexpected events after truncation: %+v", events)
	}
}

func TestMonitorDesktopInteractionLifecycle(t *testing.T) {
	const sessionID = "observed"
	client := New(t.TempDir())
	var running atomic.Bool
	var waitingStep atomic.Int64
	var trajectoryReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationService + "ListConversations":
			state := "RUN_STATE_IDLE"
			if running.Load() {
				state = "RUN_STATE_RUNNING"
			}
			fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation(sessionID, state, `{}`))
		case languageService + "GetCascadeTrajectory":
			trajectoryReads.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read trajectory request: %v", err)
				http.Error(w, "invalid request body", http.StatusBadRequest)
				return
			}
			assertBody(t, body, `{"cascadeId":"observed"}`)
			switch step := waitingStep.Load(); {
			case step == 0:
				fmt.Fprint(w, `{"trajectory":{"trajectoryId":"trajectory","steps":[]}}`)
			case step < 0:
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			default:
				fmt.Fprintf(w, `{"trajectory":{"trajectoryId":"trajectory","steps":[{"stepIndex":%d,"status":"CORTEX_STEP_STATUS_WAITING","requestedInteraction":{"permission":{"actionDescription":"Open source file","resource":{"action":"read","target":"main.go"}}}}]}}`, step)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_interactions.json", server.URL, os.Getpid(), time.Now())

	var events []protocol.TimelineEvent
	watcher := monitor{
		client:   client,
		watching: make(map[string]*watchedSession),
		emit: func(event protocol.TimelineEvent) {
			if event.Type == protocol.EventPermissionRequest || event.Type == protocol.EventPermissionResponse {
				events = append(events, event)
			}
		},
	}
	poll := func() {
		if watched := watcher.watching[sessionID]; watched != nil {
			watched.lastInteractionPoll = time.Time{}
		}
		watcher.poll(t.Context())
	}
	poll()
	if count := trajectoryReads.Load(); count != 0 {
		t.Fatalf("idle conversation triggered %d trajectory reads", count)
	}
	running.Store(true)
	waitingStep.Store(7)
	poll()
	poll()
	if count := trajectoryReads.Load(); count != 2 {
		t.Fatalf("expected two snapshots of the same waiting step, got %d", count)
	}
	assertEventTypes(t, events, protocol.EventPermissionRequest)

	waitingStep.Store(-1)
	poll()
	assertEventTypes(t, events, protocol.EventPermissionRequest)

	waitingStep.Store(0)
	poll()
	assertEventTypes(t, events, protocol.EventPermissionRequest, protocol.EventPermissionResponse)

	waitingStep.Store(8)
	poll()
	beforeIdle := trajectoryReads.Load()
	running.Store(false)
	poll()
	poll()
	if count := trajectoryReads.Load(); count != beforeIdle {
		t.Fatalf("idle transition triggered additional trajectory reads: %d != %d", count, beforeIdle)
	}
	assertEventTypes(t, events, protocol.EventPermissionRequest, protocol.EventPermissionResponse,
		protocol.EventPermissionRequest, protocol.EventPermissionResponse)
	for index, permissionID := range []string{"desktop:trajectory:7", "desktop:trajectory:7", "desktop:trajectory:8", "desktop:trajectory:8"} {
		if event := events[index]; event.PermissionID != permissionID || event.SessionID != sessionID || event.Engine != protocol.EngineDesktop {
			t.Fatalf("interaction event %d = %+v, want %s on %s", index, event, permissionID, sessionID)
		}
	}
}

func TestMonitorDoesNotReplayStepsAfterTranscriptReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	prompt := `{"step_index":0,"type":"USER_INPUT","content":"hello"}` + "\n"
	if err := os.WriteFile(path, []byte(prompt), 0600); err != nil {
		t.Fatal(err)
	}
	var events []protocol.TimelineEvent
	watcher := monitor{emit: func(event protocol.TimelineEvent) { events = append(events, event) }}
	watched := &watchedSession{path: path}
	watcher.read(t.Context(), "session", watched)
	assertEventTypes(t, events, protocol.EventUserMessage)

	replacement := filepath.Join(dir, "replacement.jsonl")
	reply := `{"step_index":1,"type":"PLANNER_RESPONSE","content":"reply"}` + "\n"
	if err := os.WriteFile(replacement, []byte(prompt+reply), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	watcher.read(t.Context(), "session", watched)
	assertEventTypes(t, events, protocol.EventUserMessage, protocol.EventTextDelta)
	if events[1].Text != "reply" {
		t.Fatalf("unexpected new event: %+v", events[1])
	}
}

func TestMonitorAdvancesPastACPTranscriptWithoutDuplicateEvents(t *testing.T) {
	client := New(t.TempDir())
	var running atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == languageService+"GetCascadeTrajectory" {
			fmt.Fprint(w, `{"trajectory":{"trajectoryId":"shared","steps":[]}}`)
			return
		}
		if r.URL.Path != conversationService+"ListConversations" {
			http.NotFound(w, r)
			return
		}
		state := "RUN_STATE_IDLE"
		if running.Load() {
			state = "RUN_STATE_RUNNING"
		}
		fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation("shared", state, `{}`))
	}))
	defer server.Close()
	writeHub(t, client, "hub_shared.json", server.URL, os.Getpid(), time.Now())
	path, err := client.transcriptPath("shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var events []protocol.TimelineEvent
	owned := false
	watcher := monitor{client: client, watching: make(map[string]*watchedSession),
		emit:     func(event protocol.TimelineEvent) { events = append(events, event) },
		suppress: func(id string, _ bool) bool { return id == "shared" && owned },
	}
	ctx := context.Background()
	watcher.poll(ctx)
	owned = true
	running.Store(true)
	appendTranscript(t, path, []byte(`{"type":"USER_INPUT","content":"ACP prompt"}`+"\n"))
	watcher.poll(ctx)
	running.Store(false)
	appendTranscript(t, path, []byte(`{"type":"PLANNER_RESPONSE","content":"ACP rep`))
	watcher.poll(ctx)
	if len(events) != 0 {
		t.Fatalf("Desktop emitted an ACP-owned turn: %+v", events)
	}
	owned = false
	running.Store(true)
	appendTranscript(t, path, []byte(`ly"}`+"\n"+`{"type":"USER_INPUT","content":"Desktop prompt"}`+"\n"))
	watcher.poll(ctx)
	assertEventTypes(t, events, protocol.EventStatusChange, protocol.EventUserMessage)
	if events[1].Text != "Desktop prompt" {
		t.Fatalf("unexpected post-handoff event: %+v", events[1])
	}
}

func appendTranscript(t *testing.T, path string, data []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.Write(data)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if writeErr != nil {
		t.Fatal(writeErr)
	}
}
