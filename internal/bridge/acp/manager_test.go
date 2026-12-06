package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestMain(m *testing.M) {
	if os.Getenv("ANDROIDAGY_TEST_MOCK_ACP") == "1" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "acp":
			os.Exit(mockACP())
		case "models":
			fmt.Fprintln(os.Stderr, "Fetching available models...")
			modelID := os.Getenv("ANDROIDAGY_TEST_MODEL_ID")
			if modelID == "" {
				modelID = "mock-model-high"
			}
			fmt.Fprintf(os.Stdout, "%s\tMock 模型\n", modelID)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func TestLegacySessionModes(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []string{"legacy", "current-only", "hybrid"} {
		t.Run(fixture, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			manager, err := New(Config{Command: executable,
				Env: []string{"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_MODES=" + fixture}})
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()

			mode := "auto"
			session, err := manager.Create(ctx, protocol.SessionCreate{CWD: t.TempDir(), Mode: mode})
			if err != nil || session.Mode != mode {
				t.Fatalf("create with %s: mode=%q, err=%v", mode, session.Mode, err)
			}
			var available []string
			switch fixture {
			case "legacy":
				available = []string{"default", "auto"}
			case "hybrid":
				available = []string{"default", "plan"}
			}
			if !slices.Equal(session.AvailableModes, available) {
				t.Fatalf("available modes: got %v, want %v", session.AvailableModes, available)
			}
			updated, err := manager.Update(ctx, session.ID, protocol.SessionUpdate{Mode: &mode})
			if err != nil || updated.Mode != mode {
				t.Fatalf("setting current mode: mode=%q, err=%v", updated.Mode, err)
			}
			unknown := "unknown"
			if _, err := manager.Update(ctx, session.ID, protocol.SessionUpdate{Mode: &unknown}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("setting unadvertised mode: %v", err)
			}
			if fixture == "hybrid" {
				plan := "plan"
				updated, err = manager.Update(ctx, session.ID, protocol.SessionUpdate{Mode: &plan})
				if err != nil || updated.Mode != plan {
					t.Fatalf("setting config option mode: mode=%q, err=%v", updated.Mode, err)
				}
			}
		})
	}
}

func TestModelsCacheRefreshAndStaleFallback(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	manager, err := New(Config{Command: executable, Env: []string{"ANDROIDAGY_TEST_MOCK_ACP=1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	check := func(ctx context.Context, id string) []protocol.ModelInfo {
		t.Helper()
		models, err := manager.Models(ctx)
		if err != nil || len(models) != 1 || models[0].ID != id {
			t.Fatalf("models: got %v, %v, want %s", models, err, id)
		}
		return models
	}
	check(ctx, "mock-model-high")[0].ID = "mutated"
	manager.config.Env = append(manager.config.Env, "ANDROIDAGY_TEST_MODEL_ID=refreshed-model")
	manager.modelsCachedAt = time.Now().Add(-4 * time.Minute)
	check(ctx, "mock-model-high")
	manager.modelsCachedAt = time.Now().Add(-5 * time.Minute)
	check(ctx, "refreshed-model")

	manager.modelsCachedAt = time.Now().Add(-5 * time.Minute)
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	check(expired, "refreshed-model")
	manager.config.Command = filepath.Join(t.TempDir(), "missing-cli")
	check(ctx, "refreshed-model")
}

func TestSessionsAndPermissions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	events := make(chan protocol.TimelineEvent, 100)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := Config{
		Command: executable, StatePath: filepath.Join(dir, "sessions.json"),
		Env: []string{"ANDROIDAGY_TEST_MOCK_ACP=1"}, Stderr: os.Stderr,
		Emit: func(event protocol.TimelineEvent) { events <- event },
	}
	manager, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	models, err := manager.Models(ctx)
	if err != nil || len(models) != 1 || models[0].Name != "Mock 模型" || models[0].Engine != protocol.EngineACP {
		t.Fatalf("models: %#v, %v", models, err)
	}
	summary, err := manager.Create(ctx, protocol.SessionCreate{
		CWD: dir, Title: "我的会话", Model: "mock-model-low", Mode: "plan",
	})
	if err != nil || summary.Model != "mock-model-low" || summary.Effort != "low" ||
		summary.Mode != "plan" || summary.ApprovalPolicy != protocol.ApprovalAsk ||
		summary.ProjectID != protocol.ACPProjectID(dir) || summary.ProjectName != filepath.Base(dir) {
		t.Fatalf("create: %+v, %v", summary, err)
	}
	id := summary.ID
	if len(manager.List()) != 1 {
		t.Fatal("created session missing from list")
	}

	if err := manager.Send(ctx, id, "same action"); err != nil {
		t.Fatal(err)
	}
	thought := waitEvent(t, ctx, events, protocol.EventThoughtDelta)
	if thought.Text != "思考" {
		t.Fatalf("unexpected thought: %+v", thought)
	}
	diff := waitEvent(t, ctx, events, protocol.EventDiff)
	if diff.Title != "probe.txt" || diff.Status != "pending" {
		t.Fatalf("unexpected diff: %+v", diff)
	}
	permission := waitEvent(t, ctx, events, protocol.EventPermissionRequest)
	if err := manager.Send(ctx, id, "overlapping prompt"); !errors.Is(err, ErrBusy) {
		t.Fatalf("overlapping prompt: %v", err)
	}
	if err := manager.Respond("other", permission.PermissionID, protocol.DecisionAllowOnce); !errors.Is(err, ErrPermissionNotFound) {
		t.Fatalf("foreign permission response: %v", err)
	}
	if err := manager.Respond(id, permission.PermissionID, "invalid"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid permission response: %v", err)
	}
	if err := manager.Respond(id, permission.PermissionID, protocol.DecisionAllowSession); err != nil {
		t.Fatal(err)
	}
	if err := manager.Respond(id, permission.PermissionID, protocol.DecisionDeny); !errors.Is(err, ErrPermissionNotFound) {
		t.Fatalf("duplicate permission response: %v", err)
	}
	checkDecision(t, ctx, events, protocol.DecisionAllowSession, "device", "allow-option")
	text := waitEvent(t, ctx, events, protocol.EventTextDelta)
	if text.Text != "答复" {
		t.Fatalf("unexpected text: %+v", text)
	}
	waitDone(t, ctx, events, "end_turn")

	if err := manager.Send(ctx, id, "same action"); err != nil {
		t.Fatal(err)
	}
	checkDecision(t, ctx, events, protocol.DecisionAllowOnce, "allow_session", "allow-option")
	waitDone(t, ctx, events, "end_turn")

	if err := manager.Send(ctx, id, "different action"); err != nil {
		t.Fatal(err)
	}
	permission = waitEvent(t, ctx, events, protocol.EventPermissionRequest)
	if err := manager.Respond(id, permission.PermissionID, protocol.DecisionDeny); err != nil {
		t.Fatal(err)
	}
	checkDecision(t, ctx, events, protocol.DecisionDeny, "device", "reject-option")
	waitDone(t, ctx, events, "end_turn")

	if err := manager.Send(ctx, id, "cancel pending"); err != nil {
		t.Fatal(err)
	}
	permission = waitEvent(t, ctx, events, protocol.EventPermissionRequest)
	if err := manager.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	checkDecision(t, ctx, events, protocol.DecisionDeny, "turn_cancelled", "")
	if err := manager.Respond(id, permission.PermissionID, protocol.DecisionAllowOnce); !errors.Is(err, ErrPermissionNotFound) {
		t.Fatalf("cancelled permission response: %v", err)
	}
	waitDone(t, ctx, events, "cancelled")

	if err := manager.Send(ctx, id, "auto pending"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ctx, events, protocol.EventPermissionRequest)
	if _, err := manager.SetApprovalPolicy(id, protocol.ApprovalAuto); err != nil {
		t.Fatal(err)
	}
	checkDecision(t, ctx, events, protocol.DecisionAllowOnce, "auto", "allow-option")
	waitDone(t, ctx, events, "end_turn")
	if err := manager.Send(ctx, id, "future auto"); err != nil {
		t.Fatal(err)
	}
	checkDecision(t, ctx, events, protocol.DecisionAllowOnce, "auto", "allow-option")
	waitDone(t, ctx, events, "end_turn")

	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	summary, err = resumed.Get(id)
	if err != nil || summary.Title != "我的会话" || summary.ApprovalPolicy != protocol.ApprovalAuto {
		t.Fatalf("stored session: %+v, %v", summary, err)
	}
	history, err := resumed.History(ctx, id, 10)
	if err != nil || len(history) != 1 || history[0].Text != "restored" {
		t.Fatalf("load history = %+v, %v", history, err)
	}
	if err := resumed.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := resumed.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted session lookup: %v", err)
	}
}

func TestACPPromptForwardsAttachmentsAndRestoresHistory(t *testing.T) {
	for _, capability := range []string{"native", "paths"} {
		t.Run(capability, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			path := filepath.Join(dir, "fixture.png")
			if err := os.WriteFile(path, []byte("image"), 0600); err != nil {
				t.Fatal(err)
			}
			attachment := protocol.AttachmentRef{ID: "fixture-image", Name: "fixture.png", Kind: protocol.AttachmentImage,
				MimeType: "image/png", Size: 5, LocalPath: path}
			metadata := []protocol.AttachmentRef{attachment}
			events := make(chan protocol.TimelineEvent, 32)
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			config := Config{Command: executable, StatePath: filepath.Join(dir, "sessions.json"),
				Env: []string{"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_CAPABILITY=" + capability,
					"ANDROIDAGY_TEST_ACP_ATTACHMENT=" + path},
				Emit: func(event protocol.TimelineEvent) { events <- event }}
			manager, err := New(config)
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()
			session, err := manager.Create(ctx, protocol.SessionCreate{CWD: dir})
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.SendWithAttachments(ctx, session.ID, "", metadata); err != nil {
				t.Fatal(err)
			}
			assertAttachmentMessage(t, waitEvent(t, ctx, events, protocol.EventUserMessage), attachment)
			waitDone(t, ctx, events, "end_turn")
			if err := manager.Close(); err != nil {
				t.Fatal(err)
			}
			resumed, err := New(config)
			if err != nil {
				t.Fatal(err)
			}
			defer resumed.Close()
			history, err := resumed.History(ctx, session.ID, 10)
			if err != nil || len(history) != 1 {
				t.Fatalf("loaded attachment history = %+v, %v", history, err)
			}
			assertAttachmentMessage(t, history[0], attachment)
		})
	}
}

func assertAttachmentMessage(t *testing.T, event protocol.TimelineEvent, attachment protocol.AttachmentRef) {
	t.Helper()
	var data protocol.UserMessageData
	if err := json.Unmarshal(event.Data, &data); err != nil || event.Type != protocol.EventUserMessage || event.Text != "" ||
		len(data.Attachments) != 1 || data.Attachments[0] != attachment {
		t.Fatalf("attachment user message = %+v, data=%+v, %v", event, data, err)
	}
}

func TestACPPlanUpdatesAndChecklistToolCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan protocol.TimelineEvent, 32)
	dir := t.TempDir()
	config := Config{Command: executable, StatePath: filepath.Join(dir, "sessions.json"),
		Env:  []string{"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_PLAN=1"},
		Emit: func(event protocol.TimelineEvent) { events <- event },
	}
	manager, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	session, err := manager.Create(ctx, protocol.SessionCreate{CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Send(ctx, session.ID, "Show the plan"); err != nil {
		t.Fatal(err)
	}
	first := waitEvent(t, ctx, events, protocol.EventPlanUpdate)
	second := waitEvent(t, ctx, events, protocol.EventPlanUpdate)
	third := waitEvent(t, ctx, events, protocol.EventPlanUpdate)
	checklist := func(event protocol.TimelineEvent, status, callID string, steps []protocol.PlanStep) {
		t.Helper()
		var plan protocol.PlanData
		if err := json.Unmarshal(event.Data, &plan); err != nil ||
			event.Engine != protocol.EngineACP || event.SessionID != session.ID ||
			event.Title != "任务列表" || event.Status != status || event.ToolCallID != callID ||
			!slices.Equal(plan.Steps, steps) {
			t.Fatalf("checklist event = %+v, steps = %+v, error = %v", event, plan.Steps, err)
		}
	}
	checklist(first, "in_progress", "", []protocol.PlanStep{
		{Title: "Review", Status: "done"}, {Title: "Ship", Status: "pending"},
	})
	checklist(second, "in_progress", "checklist", []protocol.PlanStep{
		{Title: "Review", Status: "done"}, {Title: "Ship", Status: "in_progress"},
	})
	checklist(third, "completed", "checklist", []protocol.PlanStep{
		{Title: "Review", Status: "done"}, {Title: "Ship", Status: "skipped"},
	})
	_ = waitEvent(t, ctx, events, protocol.EventDone)

	history, err := manager.History(ctx, session.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	var plans []protocol.TimelineEvent
	for _, event := range history {
		switch event.Type {
		case protocol.EventPlanUpdate:
			plans = append(plans, event)
		case protocol.EventToolCall, protocol.EventToolUpdate:
			t.Fatalf("checklist also emitted a raw tool card: %+v", event)
		}
	}
	if len(plans) != 3 {
		t.Fatalf("history checklist count = %d, want 3", len(plans))
	}

	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	config.Emit = func(event protocol.TimelineEvent) {
		if event.Type == protocol.EventPlanUpdate {
			events <- event
		}
	}
	reopened, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	history, err = reopened.History(ctx, session.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	plans = nil
	for _, event := range history {
		if event.Type == protocol.EventPlanUpdate {
			plans = append(plans, event)
		}
	}
	if len(plans) != 3 {
		t.Fatalf("replayed checklist count = %d, want 3", len(plans))
	}
	checklist(plans[0], "in_progress", "", []protocol.PlanStep{
		{Title: "Review", Status: "done"}, {Title: "Ship", Status: "pending"},
	})
	select {
	case event := <-events:
		t.Fatalf("historical checklist was emitted as a live update: %+v", event)
	default:
	}
}

func TestACPTracksLiveAndFinalUsageAndRestoresFooters(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan protocol.TimelineEvent, 32)
	config := Config{Command: executable, StatePath: filepath.Join(dir, "sessions.json"),
		Env:  []string{"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_USAGE=1"},
		Emit: func(event protocol.TimelineEvent) { events <- event }}
	manager, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	summary, err := manager.Create(ctx, protocol.SessionCreate{CWD: dir})
	if err != nil || len(summary.AvailableModels) != 4 || len(summary.AvailableEfforts) != 2 {
		t.Fatalf("model choices: %+v, %v", summary, err)
	}
	model := "mock-other-max"
	summary, err = manager.Update(ctx, summary.ID, protocol.SessionUpdate{Model: &model})
	if err != nil || summary.Model != model || summary.Effort != "max" ||
		len(summary.AvailableEfforts) != 2 || summary.AvailableEfforts[1] != "max" {
		t.Fatalf("changed model and effort choices: %+v, %v", summary, err)
	}
	if err := manager.Send(ctx, summary.ID, "usage fixture"); err != nil {
		t.Fatal(err)
	}
	live := waitEvent(t, ctx, events, protocol.EventUsageUpdate)
	if live.Usage == nil || live.Usage.ContextTokens != 120 || live.Usage.ContextWindow != 2048 || live.Usage.TokensPerSecond != nil {
		t.Fatalf("live context and absent rate: %+v", live.Usage)
	}
	current, err := manager.Get(summary.ID)
	listed := manager.List()
	if err != nil || current.Usage == nil || current.Usage.Latest == nil || current.Usage.Latest.ContextWindow != 2048 ||
		current.Usage.Cumulative != nil || current.Usage.TurnCount != 0 || len(listed) != 1 || listed[0].Usage == nil ||
		listed[0].Usage.Latest == nil || listed[0].Usage.Latest.ContextWindow != 2048 {
		t.Fatalf("live summary without completed usage: %+v, %+v, %v", current.Usage, listed, err)
	}
	live = waitEvent(t, ctx, events, protocol.EventUsageUpdate)
	if live.Usage == nil || live.Usage.DurationMs < 500 || live.Usage.TokensPerSecond == nil ||
		live.OutputTokens == nil || *live.OutputTokens != 4 {
		t.Fatalf("live counted rate: %+v", live.Usage)
	}
	done := waitEvent(t, ctx, events, protocol.EventDone)
	if done.Usage == nil || done.Usage.ContextTokens != 129 || done.Usage.ContextWindow != 2048 ||
		done.Usage.TotalTokens != 132 || done.Usage.CachedReadTokens != 100 || done.Usage.CachedWriteTokens != 3 ||
		done.Usage.ThoughtTokens != 4 || done.Usage.CacheHitPercent == nil || math.Abs(*done.Usage.CacheHitPercent-100.0/123*100) > 1e-9 ||
		done.Usage.TokensPerSecond == nil || *done.Usage.TokensPerSecond <= 0 || done.Usage.DurationMs < 1000 ||
		done.InputTokens == nil || *done.InputTokens != 20 || done.OutputTokens == nil || *done.OutputTokens != 5 {
		t.Fatalf("final usage and legacy counters: %+v (%+v)", done.Usage, done)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	history, err := resumed.History(ctx, summary.ID, 10)
	if err != nil || len(history) != 3 || history[1].Type != protocol.EventTextDelta || history[2].Usage == nil ||
		history[2].Usage.TotalTokens != 132 || history[2].Usage.ContextTokens != 129 || history[2].Type != protocol.EventDone {
		t.Fatalf("restored measured footer: %+v, %v", history, err)
	}
	summary, err = resumed.Get(summary.ID)
	if err != nil || summary.Model != model || summary.Usage == nil || summary.Usage.TurnCount != 1 ||
		summary.Usage.Latest == nil || summary.Usage.Cumulative == nil || summary.Usage.Cumulative.OutputTokens != 5 {
		t.Fatalf("restored usage and configuration: %+v, %v", summary, err)
	}
}

func TestACPCompletionKeepsLiveUsage(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		prompt      string
		liveContext int64
		context     int64
		output      int64
	}{
		{prompt: "without final context", liveContext: 75, context: 75, output: 5},
		{prompt: "live usage only", liveContext: 120, context: 140, output: 4},
		{prompt: "duration only"},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			events := make(chan protocol.TimelineEvent, 16)
			manager, err := New(Config{Command: executable, StatePath: filepath.Join(dir, "sessions.json"),
				Env:  []string{"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_USAGE=1"},
				Emit: func(event protocol.TimelineEvent) { events <- event }})
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()
			summary, err := manager.Create(ctx, protocol.SessionCreate{CWD: dir})
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Send(ctx, summary.ID, test.prompt); err != nil {
				t.Fatal(err)
			}
			live := waitEvent(t, ctx, events, protocol.EventUsageUpdate)
			done := waitEvent(t, ctx, events, protocol.EventDone)
			if live.Usage == nil || live.Usage.ContextTokens != test.liveContext {
				t.Fatalf("live snapshot: %+v", live.Usage)
			}
			summary, err = manager.Get(summary.ID)
			if err != nil {
				t.Fatal(err)
			}
			if test.context == 0 {
				if done.Usage != nil || summary.Usage != nil {
					t.Fatalf("unexpected usage for elapsed-only snapshot: %+v, %+v", done.Usage, summary.Usage)
				}
				return
			}
			if done.Usage == nil || done.Usage.ContextTokens != test.context || done.Usage.ContextWindow != 2048 ||
				done.Usage.OutputTokens != test.output {
				t.Fatalf("completion snapshot: %+v", done.Usage)
			}
			if summary.Usage == nil || summary.Usage.TurnCount != 1 || summary.Usage.Latest == nil || *summary.Usage.Latest != *done.Usage {
				t.Fatalf("completion summary: %+v", summary.Usage)
			}
		})
	}
}

func waitEvent(t *testing.T, ctx context.Context, events <-chan protocol.TimelineEvent, kind protocol.EventType) protocol.TimelineEvent {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event.Type == protocol.EventError {
				t.Fatalf("unexpected ACP error event: %s", event.Text)
			}
			if event.Type == kind {
				return event
			}
		case <-ctx.Done():
			t.Fatalf("waiting for event %s: %v", kind, ctx.Err())
		}
	}
}

func checkDecision(t *testing.T, ctx context.Context, events <-chan protocol.TimelineEvent, decision, reason, option string) {
	t.Helper()
	event := waitEvent(t, ctx, events, protocol.EventPermissionResponse)
	var data map[string]string
	if err := json.Unmarshal(event.Data, &data); err != nil || event.Decision != decision ||
		data["reason"] != reason || data["optionId"] != option {
		t.Fatalf("decision: %+v, %s, %v", event, event.Data, err)
	}
}

func waitDone(t *testing.T, ctx context.Context, events <-chan protocol.TimelineEvent, stopReason string) {
	t.Helper()
	event := waitEvent(t, ctx, events, protocol.EventDone)
	var result map[string]any
	if err := json.Unmarshal(event.Data, &result); err != nil || result["stopReason"] != stopReason {
		t.Fatalf("stop result = %s, %v", event.Data, err)
	}
}

func TestLiveACPInitializeAndLoad(t *testing.T) {
	executable, err := resolveCommand(os.Getenv("ANDROIDAGY_LIVE_AGY"))
	if err != nil {
		t.Skip("agy CLI is unavailable on this machine")
	}
	if strings.HasSuffix(strings.ToLower(executable), ".cmd") && os.Getenv("ANDROIDAGY_LIVE_AGY") == "" {
		installed := filepath.Join(filepath.Dir(filepath.Dir(executable)), "bin", "agy.exe")
		if _, err := os.Stat(installed); err != nil {
			t.Fatalf("set ANDROIDAGY_LIVE_AGY to the real executable for home-isolated testing: %v", err)
		}
		executable = installed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	home := t.TempDir()
	config := Config{Command: executable, StatePath: filepath.Join(home, "sessions.json"), HomeDir: home,
		AppDataDir: "androidagy-test", Stderr: os.Stderr}
	manager, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	session, err := manager.Create(ctx, protocol.SessionCreate{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.Model == "" {
		t.Fatalf("unexpected live session: %+v", session)
	}
	current, err := manager.find(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	modelOption, ok := current.options.lookup(modelOption)
	if !ok {
		t.Fatal("live session has no model option")
	}
	var selected string
	for _, choice := range session.AvailableModels {
		base, _, ok := current.options.modelSelection(modelOption, choice.ID)
		if ok && base != modelOption.CurrentValue && strings.HasPrefix(base, "gemini-") {
			selected = choice.ID
			break
		}
	}
	if selected == "" {
		t.Fatal("live session has no alternate Gemini model")
	}
	session, err = manager.Update(ctx, session.ID, protocol.SessionUpdate{Model: &selected})
	if err != nil || session.Model != selected {
		t.Fatalf("live model update to %s: %+v, %v", selected, session, err)
	}
	var effort string
	for _, choice := range session.AvailableEfforts {
		if choice != session.Effort {
			effort = choice
			break
		}
	}
	if effort == "" {
		t.Fatal("live model has no alternate reasoning effort")
	}
	session, err = manager.Update(ctx, session.ID, protocol.SessionUpdate{Effort: &effort})
	if err != nil || session.Effort != effort {
		t.Fatalf("live effort update to %s: %+v, %v", effort, session, err)
	}
	t.Logf("live ACP switched model to %s and effort to %s", session.Model, session.Effort)
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	loaded, err := resumed.EnsureLoaded(ctx, session.ID, session.CWD, session)
	if err != nil || loaded.Model != session.Model || loaded.Effort != session.Effort || len(loaded.AvailableModes) == 0 {
		t.Fatalf("live session/resume with persisted options: %+v, %v", loaded, err)
	}
	if err := resumed.Delete(ctx, session.ID); err != nil {
		t.Fatalf("live session/close: %v", err)
	}
	t.Logf("agy ACP protocolVersion 1 initialized, created, resumed and closed; model=%s mode=%s effort=%s", loaded.Model, loaded.Mode, loaded.Effort)
}

func mockACP() int {
	const sessionID = "mock-session"
	write := func(frame rpcMessage) {
		frame.Version = "2.0"
		fmt.Fprintf(os.Stdout, "%s\r\n", mustJSON(frame))
	}
	result := func(id json.RawMessage, value any) { write(rpcMessage{ID: id, Result: mustJSON(value)}) }
	notify := func(update map[string]any) {
		write(rpcMessage{Method: "session/update", Params: mustJSON(map[string]any{"sessionId": sessionID, "update": update})})
	}
	chunk := func(kind, text string) {
		notify(map[string]any{"sessionUpdate": kind, "content": promptContent{Type: "text", Text: text}})
	}
	testPlan := os.Getenv("ANDROIDAGY_TEST_ACP_PLAN") == "1"
	notifyPlans := func() {
		notify(map[string]any{"sessionUpdate": "plan", "entries": []map[string]string{
			{"content": "Review", "status": "completed"}, {"title": "Ship", "status": "pending"},
		}})
		notify(map[string]any{"sessionUpdate": "tool_call", "title": "update_steps", "toolCallId": "checklist",
			"rawInput": map[string]string{"steps": `[{"title":"Review","status":"done"},{"title":"Ship","status":"running"}]`}})
		notify(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "checklist",
			"args": map[string]any{"steps": []map[string]string{
				{"title": "Review", "status": "done"}, {"title": "Ship", "status": "canceled"},
			}}})
		notify(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "checklist", "status": "completed"})
	}
	options := map[string][]string{"model": {"mock-model"}, "thought_level": {"low", "high"}, "mode": {"default", "plan"}}
	current := map[string]string{"model": "mock-model", "thought_level": "high", "mode": "default"}
	modeFixture := os.Getenv("ANDROIDAGY_TEST_ACP_MODES")
	var legacyModes []map[string]string
	if modeFixture == "legacy" || modeFixture == "current-only" {
		delete(options, "mode")
	}
	if modeFixture == "current-only" {
		current["mode"] = "auto"
	} else if modeFixture != "" {
		legacyModes = []map[string]string{{"id": "default", "name": "Default"}, {"id": "auto", "name": "Auto"}}
	}
	testUsage := os.Getenv("ANDROIDAGY_TEST_ACP_USAGE") == "1"
	resumeFixture := os.Getenv("ANDROIDAGY_TEST_ACP_RESUME")
	if resumeFixture != "" && (len(os.Args) < 5 || os.Args[3] != "--app-data-dir" || os.Args[4] != "androidagy-test") {
		return 25
	}
	availableModels := []map[string]string{{"modelId": "mock-model-high"}, {"modelId": "mock-model-low"}}
	if testUsage {
		options["model"] = append(options["model"], "mock-other")
		availableModels = append(availableModels, map[string]string{"modelId": "mock-other-low"}, map[string]string{"modelId": "mock-other-max"})
	}
	sessionInfo := func() map[string]any {
		settings := make([]any, 0, len(options))
		for id, values := range options {
			choices := make([]map[string]string, 0, len(values))
			for _, value := range values {
				choices = append(choices, map[string]string{"value": value})
			}
			settings = append(settings, map[string]any{"id": id, "currentValue": current[id], "options": choices})
		}
		info := map[string]any{
			"sessionId": sessionID, "configOptions": settings,
			"models": map[string]any{"availableModels": availableModels},
		}
		if modeFixture != "" {
			info["modes"] = map[string]any{"currentModeId": current["mode"], "availableModes": legacyModes}
		}
		return info
	}
	var active json.RawMessage
	expectedOption := ""
	cancelled := false
	attachmentCapability := os.Getenv("ANDROIDAGY_TEST_ACP_CAPABILITY")
	attachment := protocol.AttachmentRef{ID: "fixture-image", Name: "fixture.png", Kind: protocol.AttachmentImage,
		MimeType: "image/png", Size: 5, LocalPath: os.Getenv("ANDROIDAGY_TEST_ACP_ATTACHMENT")}
	attachmentText := engineprompt.WithAttachments("", []protocol.AttachmentRef{attachment})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var frame rpcMessage
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.Version != "2.0" {
			return 10
		}
		switch frame.Method {
		case "initialize":
			var params struct{ ProtocolVersion int }
			if json.Unmarshal(frame.Params, &params) != nil || params.ProtocolVersion != 1 {
				return 11
			}
			result(frame.ID, map[string]any{"protocolVersion": 1,
				"agentCapabilities": map[string]any{"promptCapabilities": map[string]bool{"image": attachmentCapability == "native"}}})
		case "session/new", "session/load":
			var params sessionScope
			if json.Unmarshal(frame.Params, &params) != nil || !filepath.IsAbs(params.CWD) || params.MCPServers == nil {
				return 12
			}
			if frame.Method == "session/load" {
				if params.SessionID == "missing-shared-session" {
					write(rpcMessage{ID: frame.ID, Error: &rpcError{Code: -32002, Message: "Session not found: " + params.SessionID}})
					continue
				}
				if testUsage {
					chunk("user_message_chunk", "usage fixture")
					chunk("agent_message_chunk", "fixture result")
				} else if attachmentCapability != "" {
					chunk("user_message_chunk", attachmentText)
				} else if testPlan {
					chunk("user_message_chunk", "Show the plan")
					notifyPlans()
				} else {
					chunk("user_message_chunk", "restored")
				}
			}
			result(frame.ID, sessionInfo())
		case "session/list":
			result(frame.ID, map[string]any{"sessions": []map[string]any{{
				"sessionId": sessionID, "cwd": os.Getenv("ANDROIDAGY_TEST_ACP_CWD"),
				"title": "Existing conversation", "updatedAt": time.Unix(1, 0).UTC(),
			}}})
		case "session/resume":
			if resumeFixture == "unsupported" {
				write(rpcMessage{ID: frame.ID, Error: &rpcError{Code: -32601, Message: "Method not found"}})
				continue
			}
			var params sessionScope
			if json.Unmarshal(frame.Params, &params) != nil || params.CWD != os.Getenv("ANDROIDAGY_TEST_ACP_CWD") || params.MCPServers == nil {
				return 26
			}
			if params.SessionID == "missing-shared-session" {
				write(rpcMessage{ID: frame.ID, Error: &rpcError{Code: -32603,
					Message: "Failed to read session " + params.SessionID + "; retry, or load it with session/load"}})
				continue
			}
			if params.SessionID != sessionID {
				return 27
			}
			result(frame.ID, sessionInfo())
		case "session/set_config_option":
			var params map[string]string
			if json.Unmarshal(frame.Params, &params) != nil || params["sessionId"] != sessionID {
				return 13
			}
			if params["configId"] == "mode" && !slices.Contains(options["mode"], params["value"]) {
				return 13
			}
			current[params["configId"]] = params["value"]
			if testUsage && params["configId"] == "model" && current["model"] == "mock-other" {
				options["thought_level"] = []string{"low", "max"}
				current["thought_level"] = "low"
			}
			result(frame.ID, sessionInfo())
		case "session/set_mode":
			var params map[string]string
			if json.Unmarshal(frame.Params, &params) != nil || params["sessionId"] != sessionID ||
				params["modeId"] != "auto" || len(legacyModes) == 0 || current["mode"] == "auto" {
				return 28
			}
			current["mode"] = params["modeId"]
			result(frame.ID, struct{}{})
		case "session/prompt":
			var params struct {
				SessionID string          `json:"sessionId"`
				Prompt    []promptContent `json:"prompt"`
			}
			if json.Unmarshal(frame.Params, &params) != nil || params.SessionID != sessionID || len(params.Prompt) == 0 {
				return 14
			}
			if attachmentCapability != "" {
				last := params.Prompt[len(params.Prompt)-1]
				if last.Type != "text" || last.Text != attachmentText {
					return 21
				}
				if attachmentCapability == "native" {
					if len(params.Prompt) != 2 || params.Prompt[0].Type != "image" ||
						params.Prompt[0].MimeType != "image/png" || string(params.Prompt[0].Data) != "image" {
						return 22
					}
				} else if len(params.Prompt) != 1 {
					return 23
				}
				result(frame.ID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			if len(params.Prompt) != 1 || params.Prompt[0].Type != "text" {
				return 14
			}
			if testPlan {
				notifyPlans()
				result(frame.ID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			if testUsage {
				switch params.Prompt[0].Text {
				case "without final context":
					notify(map[string]any{"sessionUpdate": "usage_update", "inputTokens": 75, "size": 2048})
					result(frame.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"outputTokens": 5}})
					continue
				case "live usage only":
					notify(map[string]any{"sessionUpdate": "usage_update", "used": 120, "size": 2048, "outputTokens": 4})
					notify(map[string]any{"sessionUpdate": "usage_update", "used": 140})
					result(frame.ID, map[string]string{"stopReason": "end_turn"})
					continue
				case "duration only":
					notify(map[string]any{"sessionUpdate": "usage_update", "used": 0})
					result(frame.ID, map[string]string{"stopReason": "end_turn"})
					continue
				case "usage fixture":
					// Exercise the timed update and final counters below.
				default:
					return 24
				}
				notify(map[string]any{"sessionUpdate": "usage_update", "used": 120, "size": 2048})
				chunk("agent_message_chunk", "fixture result")
				notify(map[string]any{"sessionUpdate": "usage_update", "used": 129, "size": 2048, "outputTokens": 4})
				time.Sleep(2200 * time.Millisecond)
				result(frame.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{
					"inputTokens": 20, "cachedReadTokens": 100, "cachedWriteTokens": 3,
					"outputTokens": 5, "thoughtTokens": 4, "totalTokens": 132,
				}})
				continue
			}
			active, cancelled = frame.ID, false
			expectedOption = "allow-option"
			if params.Prompt[0].Text == "different action" {
				expectedOption = "reject-option"
			}
			chunk("agent_thought_chunk", "思考")
			notify(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool-1", "status": "in_progress"})
			write(rpcMessage{
				ID: json.RawMessage(`"ask-1"`), Method: "session/request_permission",
				Params: mustJSON(map[string]any{
					"sessionId": sessionID,
					"options":   []permissionOption{{ID: "allow-option", Kind: "allow_once"}, {ID: "reject-option", Kind: "reject_once"}},
					"toolCall": map[string]any{
						"toolCallId": "tool-1", "name": "write_file", "kind": "edit", "status": "pending",
						"rawInput": map[string]string{"text": params.Prompt[0].Text},
						"content":  []map[string]string{{"type": "diff", "path": "probe.txt", "newText": "probe"}},
					},
				}),
			})
		case "session/cancel":
			if len(frame.ID) != 0 {
				return 15
			}
			cancelled = true
		case "session/close":
			result(frame.ID, map[string]any{})
		case "":
			var outcome map[string]map[string]string
			if string(frame.ID) != `"ask-1"` || json.Unmarshal(frame.Result, &outcome) != nil {
				return 16
			}
			choice := outcome["outcome"]
			if cancelled {
				if choice["outcome"] != "cancelled" {
					return 17
				}
				result(active, map[string]string{"stopReason": "cancelled"})
				continue
			}
			if choice["outcome"] != "selected" || choice["optionId"] != expectedOption {
				return 18
			}
			notify(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "status": "completed"})
			chunk("agent_message_chunk", "答复")
			result(active, map[string]string{"stopReason": "end_turn"})
		default:
			return 19
		}
	}
	if scanner.Err() != nil {
		return 20
	}
	return 0
}
