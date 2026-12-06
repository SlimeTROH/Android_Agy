package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestMain(m *testing.M) {
	if os.Getenv("ANDROIDAGY_TEST_BRIDGE_HISTORY_ACP") == "1" && len(os.Args) > 1 && (os.Args[1] == "acp" || os.Args[1] == "models") {
		if started := os.Getenv("ANDROIDAGY_TEST_BRIDGE_ACP_STARTED"); started != "" {
			if err := os.WriteFile(started, nil, 0600); err != nil {
				os.Exit(1)
			}
		}
		if os.Args[1] == "models" {
			if _, err := io.WriteString(os.Stdout, "model-acp\tACP Model\n"); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
		if err := serveHistoryACP(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const (
	historyFixtureReplay    = "untimed ACP replay"
	routingFixtureSessionID = "fixture-acp-created"
)

func serveHistoryACP() error {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
			} `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			return err
		}
		if request.ID == nil {
			continue
		}
		result := map[string]any{}
		switch request.Method {
		case "initialize":
			result["protocolVersion"] = 1
		case "session/new":
			result["sessionId"] = routingFixtureSessionID
			result["modes"] = map[string]any{
				"currentModeId":  "default",
				"availableModes": []map[string]string{{"id": "default", "name": "Default"}, {"id": "plan", "name": "Plan"}, {"id": "auto", "name": "Auto"}},
			}
		case "session/prompt":
			result["stopReason"] = "end_turn"
		case "session/load":
			if err := encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": request.Params.SessionID, "update": map[string]any{
						"sessionUpdate": "user_message_chunk",
						"content":       map[string]string{"type": "text", "text": historyFixtureReplay},
					},
				},
			}); err != nil {
				return err
			}
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func newRoutingACPManager(t *testing.T, registered ...protocol.SessionSummary) (*acp.Manager, string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(t.TempDir(), "acp-started")
	config := acp.Config{
		Command: executable,
		Env:     []string{"ANDROIDAGY_TEST_BRIDGE_HISTORY_ACP=1", "ANDROIDAGY_TEST_BRIDGE_ACP_STARTED=" + started},
	}
	if len(registered) > 0 {
		config.StatePath = filepath.Join(t.TempDir(), "acp.json")
		rows := make([]map[string]protocol.SessionSummary, 0, len(registered))
		for _, summary := range registered {
			rows = append(rows, map[string]protocol.SessionSummary{"summary": summary})
		}
		if err := os.WriteFile(config.StatePath, protocol.JSON(rows), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manager, err := acp.New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	return manager, started
}

func assertACPDidNotStart(t *testing.T, started string) {
	t.Helper()
	if _, err := os.Stat(started); !os.IsNotExist(err) {
		t.Fatalf("native Desktop session started ACP: %v", err)
	}
}

func TestNativeDesktopSessionReadsAndSendsWithoutACP(t *testing.T) {
	const id, recorded, followup = "native-followup", "Desktop transcript", "Follow-up from phone"
	home := t.TempDir()
	transcript := filepath.Join(home, ".gemini", "antigravity", "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0700); err != nil {
		t.Fatal(err)
	}
	step := protocol.JSON(map[string]any{"type": "USER_INPUT", "content": recorded, "created_at": time.Now().UTC()})
	if err := os.WriteFile(transcript, append(step, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	var gets, sends atomic.Int32
	var reviewed, running atomic.Bool
	client := newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testConversationService + "GetConversation":
			gets.Add(1)
			preset, runState := "AGENT_PERMISSION_PRESET_DEFAULT", "RUN_STATE_IDLE"
			if reviewed.Load() {
				preset = "AGENT_PERMISSION_PRESET_REQUEST_REVIEW"
			}
			if running.Load() {
				runState = "RUN_STATE_RUNNING"
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"annotations":{"title":"Desktop task","permissionPreset":%q},"state":{"runState":%q}}`, id, preset, runState)
		case testLanguageService + "UpdateConversationAnnotations":
			if got := readDesktopPreset(t, req, id); got != "AGENT_PERMISSION_PRESET_REQUEST_REVIEW" {
				t.Errorf("Desktop preset = %q, want Request Review", got)
			}
			reviewed.Store(true)
			_, _ = io.WriteString(w, `{}`)
		case testLanguageService + "GetCascadeTrajectory":
			_, _ = io.WriteString(w, `{"trajectory":{"trajectoryId":"native-followup","steps":[]}}`)
		case testLanguageService + "SendUserCascadeMessage":
			sends.Add(1)
			assertDesktopPrompt(t, req, id, followup, "")
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t, protocol.SessionSummary{
		ID: id, Engine: protocol.EngineACP, Status: protocol.StatusIdle, CWD: t.TempDir(),
		Mode: "plan", AvailableModes: []string{"plan"}, ApprovalPolicy: protocol.ApprovalAuto,
	})
	if stored, err := manager.Get(id); err != nil || stored.Mode != "plan" || manager.IsRunning(id) {
		t.Fatalf("expected an idle ACP registry entry for the Desktop session: %+v, %v", stored, err)
	}
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard), workspaces: []protocol.WorkspaceInfo{{Path: home}}}
	result, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsGet, SessionID: id})
	wantModes := []string{"request-review", "default", "auto", "turbo"}
	if detail, ok := result.(protocol.SessionDetail); err != nil || !ok || detail.Session.ID != id ||
		detail.Session.Engine != protocol.EngineDesktop || detail.Session.Mode != "default" ||
		detail.Session.ApprovalPolicy != protocol.ApprovalAsk || !slices.Equal(detail.Session.AvailableModes, wantModes) ||
		countUserPrompt(detail.History, recorded) != 1 || gets.Load() == 0 {
		t.Fatalf("native session read = %+v, %v; Desktop gets=%d", result, err, gets.Load())
	}
	assertACPDidNotStart(t, started)
	if _, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsSend, SessionID: id,
		Data: protocol.JSON(protocol.SessionSend{Text: followup})}); err != nil || sends.Load() != 1 {
		t.Fatalf("native session send = %v; Desktop sends=%d", err, sends.Load())
	}
	mode := "request-review"
	result, err = d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsUpdate, SessionID: id,
		Data: protocol.JSON(protocol.SessionUpdate{Mode: &mode})})
	if updated, ok := result.(protocol.SessionSummary); err != nil || !ok || updated.Mode != mode ||
		!slices.Equal(updated.AvailableModes, wantModes) {
		t.Fatalf("native session mode update = %+v, %v", result, err)
	}
	if event, ok := d.pending.pop(); !ok || event.Method != protocol.MethodSessionStatus || event.SessionID != id {
		t.Fatalf("Desktop mode update missing from catalog events: %+v", event)
	}
	running.Store(true)
	if _, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsSend, SessionID: id,
		Data: protocol.JSON(protocol.SessionSend{Text: followup})}); err != nil || sends.Load() != 2 {
		t.Fatalf("native session mid-run send = %v; Desktop sends=%d", err, sends.Load())
	}
	result, err = d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsGet, SessionID: id})
	if detail, ok := result.(protocol.SessionDetail); err != nil || !ok || detail.Session.Mode != mode ||
		detail.Session.Status != protocol.StatusRunning {
		t.Fatalf("native session lost updated mode: %+v, %v", result, err)
	}
	assertACPDidNotStart(t, started)
}

func TestRunningDesktopSessionUpdatesPresetAndPublishesStatus(t *testing.T) {
	const id = "running-controls"
	home := t.TempDir()
	var preset atomic.Value
	preset.Store("AGENT_PERMISSION_PRESET_DEFAULT")
	client := newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testConversationService + "GetConversation":
			_, _ = fmt.Fprintf(w, `{"id":%q,"annotations":{"title":"Running task","permissionPreset":%q},"state":{"runState":"RUN_STATE_RUNNING"}}`, id, preset.Load())
		case testLanguageService + "UpdateConversationAnnotations":
			preset.Store(readDesktopPreset(t, req, id))
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard)}
	auto := "auto"
	for _, tc := range []struct {
		method string
		body   any
		mode   string
		preset string
		policy protocol.ApprovalPolicy
	}{
		{protocol.MethodSessionsUpdate, protocol.SessionUpdate{Mode: &auto}, "auto", "AGENT_PERMISSION_PRESET_AUTO", protocol.ApprovalAuto},
		{protocol.MethodSessionsSetApproval, protocol.ApprovalPolicySet{ApprovalPolicy: protocol.ApprovalAsk}, "default", "AGENT_PERMISSION_PRESET_DEFAULT", protocol.ApprovalAsk},
		{protocol.MethodSessionsSetApproval, protocol.ApprovalPolicySet{ApprovalPolicy: protocol.ApprovalAuto}, "turbo", "AGENT_PERMISSION_PRESET_TURBO", protocol.ApprovalAuto},
	} {
		result, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: tc.method, SessionID: id, Data: protocol.JSON(tc.body)})
		updated, ok := result.(protocol.SessionSummary)
		if err != nil || !ok || updated.Status != protocol.StatusRunning || updated.Mode != tc.mode || updated.ApprovalPolicy != tc.policy || preset.Load() != tc.preset {
			t.Fatalf("running Desktop %s result = %+v, %v; preset=%s", tc.method, result, err, preset.Load())
		}
		event, ok := d.pending.pop()
		var published protocol.SessionSummary
		if !ok || event.Method != protocol.MethodSessionStatus || event.SessionID != id || json.Unmarshal(event.Data, &published) != nil || published.Mode != updated.Mode || published.ApprovalPolicy != updated.ApprovalPolicy {
			t.Fatalf("running Desktop %s missing from status events: %+v", tc.method, event)
		}
	}
	model := "different-model"
	response := d.execute(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsUpdate, SessionID: id,
		Data: protocol.JSON(protocol.SessionUpdate{Model: &model})})
	if response.Error == nil || response.Error.Code != protocol.CodeBusy {
		t.Fatalf("running Desktop model change should remain blocked: %+v", response)
	}
	assertACPDidNotStart(t, started)
}

func TestDesktopMetadataPublicationSurvivesPartialUsage(t *testing.T) {
	manager, _ := newRoutingACPManager(t)
	d := &daemon{acp: manager, pending: newEventQueue(io.Discard)}
	now := time.Now().UTC()
	const id = "mode-changed-on-pc"
	d.desktopCatalog.Store(id, protocol.SessionSummary{
		ID: id, Engine: protocol.EngineDesktop, Status: protocol.StatusRunning,
		Title: "Original title", Mode: "default", ApprovalPolicy: protocol.ApprovalAsk, CreatedAt: now.Add(-time.Hour),
	})
	d.publishDesktopSummary(protocol.SessionSummary{
		ID: id, Status: protocol.StatusRunning, Mode: "auto", Title: "Renamed on PC", UpdatedAt: now,
	})
	d.publishDesktopSummary(protocol.SessionSummary{
		ID: id, Status: protocol.StatusRunning, UpdatedAt: now.Add(-time.Millisecond),
		Usage: &protocol.SessionUsage{TurnCount: 2},
	})
	for i := 0; i < 2; i++ {
		event, ok := d.pending.pop()
		if !ok || event.Method != protocol.MethodSessionStatus {
			t.Fatalf("missing Desktop session status: %+v", event)
		}
		var published protocol.SessionSummary
		if err := json.Unmarshal(event.Data, &published); err != nil {
			t.Fatal(err)
		}
		if published.Mode != "auto" || published.ApprovalPolicy != protocol.ApprovalAuto || published.Title != "Renamed on PC" || !published.UpdatedAt.Equal(now) {
			t.Fatalf("published stale Desktop controls: %+v", published)
		}
		if i == 1 && (published.Usage == nil || published.Usage.TurnCount != 2) {
			t.Fatalf("partial usage was not published: %+v", published)
		}
	}
}

func TestNativeDesktopSessionUpdatesControlsWithoutACP(t *testing.T) {
	const id, title, followup = "native-controls", "Renamed from phone", "Follow-up from phone"
	const extraHighModel = "MODEL_PLACEHOLDER_M402"
	home := t.TempDir()
	var metadataUpdated atomic.Bool
	var sends atomic.Int32
	var preset atomic.Value
	preset.Store("AGENT_PERMISSION_PRESET_DEFAULT")
	client := newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testConversationService + "GetConversation":
			name, archived := "Desktop task", false
			if metadataUpdated.Load() {
				name, archived = title, true
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"annotations":{"title":%q,"archived":%t,"permissionPreset":%q}}`, id, name, archived, preset.Load())
		case testConversationService + "UpdateConversation":
			var got struct {
				ID          string `json:"conversationId"`
				Annotations struct {
					Title    string
					Archived bool
				}
			}
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ID != id || got.Annotations.Title != title || !got.Annotations.Archived {
				t.Errorf("unexpected Desktop metadata update: %+v, %v", got, err)
			}
			metadataUpdated.Store(true)
			_, _ = fmt.Fprintf(w, `{"id":%q,"annotations":{"title":%q,"archived":true,"permissionPreset":%q}}`, id, title, preset.Load())
		case testLanguageService + "UpdateConversationAnnotations":
			preset.Store(readDesktopPreset(t, req, id))
			_, _ = io.WriteString(w, `{}`)
		case testLanguageService + "GetAvailableModels":
			_, _ = fmt.Fprintf(w, `{"response":{"models":{
				"model-low":{"displayName":"Model (Low)"},
				"model-high":{"displayName":"Model (High)"},
				"model-xhigh":{"displayName":"Model (Extra High)","model":%q}
			}}}`, extraHighModel)
		case testLanguageService + "GetCascadeTrajectory":
			_, _ = io.WriteString(w, `{"trajectory":{"steps":[]}}`)
		case testLanguageService + "SendUserCascadeMessage":
			assertDesktopPrompt(t, req, id, followup, extraHighModel)
			if got := preset.Load().(string); got != "AGENT_PERMISSION_PRESET_TURBO" {
				t.Errorf("Desktop follow-up preset = %q, want Turbo", got)
			}
			sends.Add(1)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard), workspaces: []protocol.WorkspaceInfo{{Path: home}}}
	name, archived, review := title, true, "request-review"
	model, high, xhigh := "model-low", "high", "xhigh"
	auto, ask := protocol.ApprovalAuto, protocol.ApprovalAsk
	for _, tc := range []struct {
		name     string
		input    protocol.SessionUpdate
		mode     string
		preset   string
		approval protocol.ApprovalPolicy
		model    string
		label    string
		effort   string
	}{
		{name: "combined controls and Hub metadata", input: protocol.SessionUpdate{
			Title: &name, Archived: &archived, Mode: &review, ApprovalPolicy: &auto, Model: &model, Effort: &high,
		}, mode: review, preset: "AGENT_PERMISSION_PRESET_REQUEST_REVIEW", approval: ask, model: "model-high", label: "Model (High)", effort: high},
		{name: "effort only", input: protocol.SessionUpdate{Effort: &xhigh},
			mode: review, preset: "AGENT_PERMISSION_PRESET_REQUEST_REVIEW", approval: ask, model: "model-xhigh", label: "Model (Extra High)", effort: xhigh},
		{name: "automatic approval alone", input: protocol.SessionUpdate{ApprovalPolicy: &auto},
			mode: "turbo", preset: "AGENT_PERMISSION_PRESET_TURBO", approval: auto, model: "model-xhigh", label: "Model (Extra High)", effort: xhigh},
		{name: "ask approval alone", input: protocol.SessionUpdate{ApprovalPolicy: &ask},
			mode: "default", preset: "AGENT_PERMISSION_PRESET_DEFAULT", approval: ask, model: "model-xhigh", label: "Model (Extra High)", effort: xhigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(got protocol.SessionSummary) {
				t.Helper()
				if got.ID != id || got.Engine != protocol.EngineDesktop || got.Title != title || !got.Archived ||
					got.Mode != tc.mode || got.ApprovalPolicy != tc.approval ||
					got.Model != tc.model || got.ModelName != tc.label || got.Effort != tc.effort {
					t.Fatalf("Desktop controls = %+v; want mode %q, approval %q, model %q, effort %q",
						got, tc.mode, tc.approval, tc.model, tc.effort)
				}
			}
			result, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsUpdate, SessionID: id, Data: protocol.JSON(tc.input)})
			updated, ok := result.(protocol.SessionSummary)
			if err != nil || !ok {
				t.Fatalf("update Desktop controls: %+v, %v", result, err)
			}
			if got := preset.Load().(string); got != tc.preset {
				t.Fatalf("Desktop stored preset = %q, want %q", got, tc.preset)
			}
			check(updated)
			event, ok := d.pending.pop()
			if !ok || event.Method != protocol.MethodSessionStatus || event.SessionID != id {
				t.Fatalf("Desktop update missing from published events: %+v", event)
			}
			var published protocol.SessionSummary
			if err := json.Unmarshal(event.Data, &published); err != nil {
				t.Fatal(err)
			}
			check(published)
			result, err = d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsGet, SessionID: id})
			if detail, ok := result.(protocol.SessionDetail); err != nil || !ok {
				t.Fatalf("read Desktop controls: %+v, %v", result, err)
			} else {
				check(detail.Session)
			}
			if tc.mode == "turbo" {
				if _, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsSend, SessionID: id,
					Data: protocol.JSON(protocol.SessionSend{Text: followup})}); err != nil || sends.Load() != 1 {
					t.Fatalf("Desktop send with automatic approval: %v; sends=%d", err, sends.Load())
				}
			}
		})
	}
	unsupportedMode := "plan"
	rejected := d.execute(t.Context(), protocol.Envelope{Method: protocol.MethodSessionsUpdate, SessionID: id,
		Data: protocol.JSON(protocol.SessionUpdate{Mode: &unsupportedMode})})
	if rejected.Error == nil || rejected.Error.Code != protocol.CodeUnsupported {
		t.Fatalf("unsupported Desktop mode should be rejected by Desktop: %+v", rejected)
	}
	assertACPDidNotStart(t, started)
}

func TestRunningDesktopSessionIncludesAndHandlesPendingInteraction(t *testing.T) {
	const id = "native-waiting"
	const permissionID = "desktop:traj-1:3"
	var handled atomic.Bool
	client := newDesktopTestClient(t, t.TempDir(), func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testConversationService + "GetConversation":
			_, _ = fmt.Fprintf(w, `{"id":%q,"state":{"runState":"RUN_STATE_RUNNING"}}`, id)
		case testLanguageService + "GetCascadeTrajectory":
			var got struct {
				ID string `json:"cascadeId"`
			}
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ID != id {
				t.Errorf("unexpected Desktop trajectory request: %+v, %v", got, err)
			}
			if handled.Load() {
				_, _ = io.WriteString(w, `{"trajectory":{"trajectoryId":"traj-1","steps":[]}}`)
			} else {
				_, _ = io.WriteString(w, `{"trajectory":{"trajectoryId":"traj-1","steps":[{"stepIndex":3,"status":"CORTEX_STEP_STATUS_WAITING","requestedInteraction":{"permission":{"actionDescription":"Read file","resource":{"action":"read","target":"notes.txt"}}}}]}}`)
			}
		case testLanguageService + "HandleCascadeUserInteraction":
			var got struct {
				ID          string `json:"cascadeId"`
				Interaction struct {
					TrajectoryID string `json:"trajectoryId"`
					StepIndex    int64  `json:"stepIndex"`
					Permission   struct {
						Allow bool
						Scope string
					}
				}
			}
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ID != id ||
				got.Interaction.TrajectoryID != "traj-1" || got.Interaction.StepIndex != 3 ||
				!got.Interaction.Permission.Allow || got.Interaction.Permission.Scope != "PERMISSION_SCOPE_ONCE" {
				t.Errorf("unexpected Desktop permission response: %+v, %v", got, err)
			}
			handled.Store(true)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard)}
	watch := protocol.Envelope{Method: protocol.MethodSessionsGet, SessionID: id}
	result, err := d.sessionCommand(t.Context(), watch)
	detail, ok := result.(protocol.SessionDetail)
	if err != nil || !ok || detail.Session.Status != protocol.StatusRunning || len(detail.History) != 1 {
		t.Fatalf("running Desktop session without pending interaction: %+v, %v", result, err)
	}
	if event := detail.History[0]; event.Type != protocol.EventPermissionRequest || event.Engine != protocol.EngineDesktop ||
		event.SessionID != id || event.PermissionID != permissionID {
		t.Fatalf("unexpected pending Desktop interaction: %+v", event)
	}
	response := protocol.PermissionRespond{PermissionID: permissionID, Decision: protocol.DecisionAllowOnce}
	if _, err := d.sessionCommand(t.Context(), protocol.Envelope{Method: protocol.MethodPermissionRespond,
		SessionID: id, Data: protocol.JSON(response)}); err != nil || !handled.Load() {
		t.Fatalf("Desktop permission response not forwarded: %v", err)
	}
	result, err = d.sessionCommand(t.Context(), watch)
	if detail, ok := result.(protocol.SessionDetail); err != nil || !ok || len(detail.History) != 0 {
		t.Fatalf("answered Desktop interaction remained pending: %+v, %v", result, err)
	}
	assertACPDidNotStart(t, started)
}

func TestHealthyDesktopMissingSessionDoesNotDiscoverACP(t *testing.T) {
	client := newDesktopTestClient(t, t.TempDir(), func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testConversationService + "GetConversation":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":"not_found"}`)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard)}
	reply := d.execute(t.Context(), protocol.Envelope{
		Method: protocol.MethodSessionsSend, SessionID: "missing-native",
		Data: protocol.JSON(protocol.SessionSend{Text: "Follow-up from phone"}),
	})
	if reply.Error == nil || reply.Error.Code != protocol.CodeNotFound {
		t.Fatalf("expected Desktop not-found response: %+v", reply)
	}
	assertACPDidNotStart(t, started)
}

func TestGetSessionMergesCachedACPIntoLatestDesktopPage(t *testing.T) {
	const id = "shared-history-fixture"
	const desktopPrompt = "newest Desktop prompt"
	const livePrompt = "unflushed live ACP prompt"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	home := t.TempDir()
	transcript := filepath.Join(home, ".gemini", "antigravity", "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0700); err != nil {
		t.Fatal(err)
	}
	older := protocol.JSON(map[string]any{"type": "USER_INPUT", "content": "earlier Desktop prompt", "created_at": time.Now().Add(-time.Hour).UTC()})
	step := protocol.JSON(map[string]any{"type": "USER_INPUT", "content": desktopPrompt, "created_at": time.Now().Add(-time.Minute).UTC()})
	if err := os.WriteFile(transcript, append(append(append(older, '\n'), step...), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	completed := make(chan struct{}, 1)
	manager, err := acp.New(acp.Config{
		Command: executable, AppDataDir: "antigravity", Env: []string{"ANDROIDAGY_TEST_BRIDGE_HISTORY_ACP=1"},
		Emit: func(event protocol.TimelineEvent) {
			if event.Type == protocol.EventDone {
				completed <- struct{}{}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	native := protocol.SessionSummary{ID: id, Engine: protocol.EngineDesktop, CWD: home}
	if _, err := manager.EnsureLoaded(ctx, id, home, native); err != nil {
		t.Fatal(err)
	}
	if err := manager.Send(ctx, id, livePrompt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-completed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	local, err := manager.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{acp: manager, desktop: desktop.New(home)}
	current := unifiedSession{desktop: native, acp: local}
	detail, err := d.getSession(ctx, current, 1, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if countUserPrompt(detail.History, desktopPrompt) != 1 || countUserPrompt(detail.History, livePrompt) != 1 ||
		countUserPrompt(detail.History, historyFixtureReplay) != 0 {
		t.Fatalf("getSession lost native or live history: %+v", detail.History)
	}
	if !detail.HasMoreHistory || detail.NextBeforeIndex == nil || *detail.NextBeforeIndex != 1 {
		t.Fatalf("latest page lost its Desktop cursor after merging ACP history: %+v", detail)
	}
	previous, err := d.getSession(ctx, current, 1, false, detail.NextBeforeIndex)
	if err != nil || len(previous.History) != 1 || countUserPrompt(previous.History, "earlier Desktop prompt") != 1 ||
		previous.HasMoreHistory || previous.NextBeforeIndex != nil {
		t.Fatalf("earlier page must contain only Desktop history: %+v, %v", previous, err)
	}
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	// ACP replay is still available if the Desktop Hub is offline.
	current.desktopErr = desktop.ErrUnavailable
	detail, err = d.getSession(ctx, current, 10, false, nil)
	if err != nil || countUserPrompt(detail.History, historyFixtureReplay) != 1 {
		t.Fatalf("getSession did not load ACP replay without a Desktop transcript: %+v, %v", detail.History, err)
	}
}

func TestUnifiedCatalogPreservesNativeMetadataAndLiveACP(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	native := protocol.SessionSummary{ID: "shared", Engine: protocol.EngineDesktop, Title: "Native title",
		ProjectID: "native-project", ProjectName: "Native workspace", ProjectPath: root, CWD: root,
		Status: protocol.StatusRunning, Archived: true, UpdatedAt: now, CreatedAt: now.Add(-time.Hour),
		Model: "desktop-model", Usage: &protocol.SessionUsage{TurnCount: 2, Latest: &protocol.UsageMetrics{
			InputTokens: 80, ContextTokens: 100, ContextWindow: 1000000}}}
	local := protocol.SessionSummary{ID: native.ID, Engine: protocol.EngineACP, Title: "ACP title",
		CWD: filepath.Join(root, "nested"), Status: protocol.StatusIdle, Model: "acp-model", ModelName: "ACP model",
		AvailableModels: []protocol.ModelInfo{{ID: "acp-model"}}, AvailableEfforts: []string{"high"}, AvailableModes: []string{"plan"},
		Effort: "high", Mode: "plan", ApprovalPolicy: protocol.ApprovalAuto, UpdatedAt: now.Add(time.Second)}
	d := &daemon{}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var active, supplemental protocol.SessionSummary
	var originalLocalWindow, originalLocalContext int64
	d.acp, err = acp.New(acp.Config{
		Command: executable, AppDataDir: "antigravity", Env: []string{"ANDROIDAGY_TEST_BRIDGE_HISTORY_ACP=1"},
		Emit: func(event protocol.TimelineEvent) {
			if event.Type != protocol.EventStatusChange || event.Status != protocol.StatusRunning {
				return
			}
			live := local
			live.Status = protocol.StatusRunning
			live.Usage = &protocol.SessionUsage{Latest: &protocol.UsageMetrics{OutputTokens: 7}}
			active = d.mergeSession(native, live)
			originalLocalWindow, originalLocalContext = live.Usage.Latest.ContextWindow, live.Usage.Latest.ContextTokens
			live.Usage.Latest.ContextWindow, live.Usage.Latest.ContextTokens = 200000, 200
			supplemental = d.mergeSession(native, live)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.acp.Close()
	rows := d.mergeCatalog(map[string]protocol.SessionSummary{native.ID: native}, []protocol.SessionSummary{local})
	if len(rows) != 1 {
		t.Fatalf("duplicate conversation in catalog: %+v", rows)
	}
	got := rows[0]
	if !got.Archived || got.Status != protocol.StatusRunning || got.Model != native.Model ||
		got.ProjectID != native.ProjectID || got.ProjectName != native.ProjectName || got.ProjectPath != root || got.CWD != native.CWD ||
		got.Title != native.Title || got.UpdatedAt != native.UpdatedAt || got.CreatedAt != native.CreatedAt || got.ApprovalPolicy != protocol.ApprovalAsk ||
		got.Mode != "default" || !slices.Equal(got.AvailableModes, desktop.AvailableModes()) || got.Usage != native.Usage {
		t.Fatalf("idle ACP entry replaced native Desktop metadata: %+v", got)
	}
	if _, err := d.acp.EnsureLoaded(t.Context(), native.ID, root, native); err != nil {
		t.Fatal(err)
	}
	if err := d.acp.Send(t.Context(), native.ID, "live ACP fixture"); err != nil {
		t.Fatal(err)
	}
	if active.ModelName != local.ModelName || active.Model != local.Model || active.CWD != local.CWD ||
		active.Mode != local.Mode || active.Effort != local.Effort || active.ApprovalPolicy != protocol.ApprovalAuto {
		t.Fatalf("active ACP settings were lost: %+v", active)
	}
	if report := active.Usage; report == nil || report.TurnCount != 2 || report.Latest.OutputTokens != 7 ||
		report.Latest.ContextWindow != 1000000 || report.Latest.ContextTokens != 100 {
		t.Fatalf("live ACP telemetry lost Desktop usage or context: %+v", report)
	}
	if originalLocalWindow != 0 || originalLocalContext != 0 {
		t.Fatalf("merging modified the original ACP context: %d, %d", originalLocalWindow, originalLocalContext)
	}
	if latest := supplemental.Usage.Latest; latest.ContextWindow != 200000 || latest.ContextTokens != 200 {
		t.Fatalf("reported ACP context was overwritten: %+v", latest)
	}
}

func TestSessionContextWindowUsesDesktopModelLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/product.v1.ConversationService/ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case "/exa.language_server_pb.LanguageServerService/GetAvailableModels":
			_, _ = io.WriteString(w, `{"response":{"models":{"known-model":{"maxTokens":200000}}}}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	home := t.TempDir()
	hubDir := filepath.Join(home, ".gemini", "antigravity", "daemon")
	if err := os.MkdirAll(hubDir, 0700); err != nil {
		t.Fatal(err)
	}
	hub := protocol.JSON(map[string]any{
		"pid": os.Getpid(), "httpPort": server.Listener.Addr().(*net.TCPAddr).Port, "csrfToken": "fixture-csrf",
	})
	if err := os.WriteFile(filepath.Join(hubDir, "hub_test.json"), hub, 0600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{desktop: desktop.New(home)}
	cached := &protocol.SessionUsage{Latest: &protocol.UsageMetrics{ContextTokens: 500}}
	summary := protocol.SessionSummary{Model: "known-model", Usage: cached}
	d.fillContextWindow(t.Context(), &summary)
	if latest := summary.Usage.Latest; latest.ContextWindow != 200000 || latest.ContextTokens != 500 {
		t.Fatalf("missing model context limit: %+v", latest)
	}
	if cached.Latest.ContextWindow != 0 {
		t.Fatalf("filling the model limit modified cached usage: %+v", cached.Latest)
	}
}

func TestACPTurnSuppressesDesktopUntilIdleDrain(t *testing.T) {
	d := &daemon{}
	if !d.turns.claim("shared") || d.turns.claim("shared") || d.suppressDesktop("unrelated", true) {
		t.Fatal("incorrect ACP ownership")
	}
	if !d.suppressDesktop("shared", false) {
		t.Fatal("ACP turn did not suppress transcript")
	}
	d.turns.finish("shared")
	if !d.suppressDesktop("shared", true) || !d.suppressDesktop("shared", false) || d.suppressDesktop("shared", true) {
		t.Fatal("Desktop cursor was not drained exactly through the first idle poll")
	}
}

func TestHistoryKeepsEarlierTurnsAndDeduplicatesMirroredACP(t *testing.T) {
	now := time.Now().UTC()
	event := func(kind protocol.EventType, text string, offset time.Duration) protocol.TimelineEvent {
		return protocol.TimelineEvent{Type: kind, Text: text, Timestamp: now.Add(offset)}
	}
	native := []protocol.TimelineEvent{
		event(protocol.EventUserMessage, "earlier", -time.Hour),
		event(protocol.EventTextDelta, "history", -time.Hour),
		event(protocol.EventUserMessage, "shared", 0),
		event(protocol.EventTextDelta, "same response", time.Second),
	}
	local := []protocol.TimelineEvent{
		event(protocol.EventUserMessage, "shared", 0),
		event(protocol.EventTextDelta, "same response", time.Second),
		event(protocol.EventDone, "", time.Second),
		event(protocol.EventUserMessage, "new", 2*time.Second),
		event(protocol.EventTextDelta, "streaming", 2*time.Second),
	}
	merged := mergeSessionHistory(native, local, 20)
	if len(merged) != 7 || merged[0].Text != "earlier" || merged[4].Type != protocol.EventDone || merged[5].Text != "new" {
		t.Fatalf("unexpected merged timeline: %+v", merged)
	}
}

func TestHistoryDeduplicatesDesktopRequestEnvelopeAndACPReplay(t *testing.T) {
	const wrapped = "<USER_REQUEST>\nwrite the summary\n</USER_REQUEST>\n<ADDITIONAL_METADATA>source</ADDITIONAL_METADATA>"
	native := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, Text: wrapped},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineDesktop, Text: "summary"},
	}
	local := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: "write the summary"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineACP, Text: "summary"},
	}
	if merged := mergeSessionHistory(native, local, 10); len(merged) != 2 || merged[0].Text != wrapped {
		t.Fatalf("Desktop and ACP copies formed two turns: %+v", merged)
	}
}

func TestHistoryDeduplicatesSplitPlanReplay(t *testing.T) {
	native := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, Text: "<USER_REQUEST>\n/plan draft the summary\n</USER_REQUEST>"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineDesktop, Text: "summary"},
	}
	local := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: "/plan"},
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: " draft the summary"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineACP, Text: "summary"},
	}
	if merged := mergeSessionHistory(native, local, 10); len(merged) != 2 || merged[0].Text != native[0].Text {
		t.Fatalf("Desktop and split ACP plan replay formed two turns: %+v", merged)
	}
}

func TestDisplayedWorkspaceIsNotANewFileAuthorization(t *testing.T) {
	manager, _ := newRoutingACPManager(t)
	d := &daemon{acp: manager, workspaces: []protocol.WorkspaceInfo{{Path: t.TempDir()}}}
	local := protocol.SessionSummary{ID: "shared", Engine: protocol.EngineACP, CWD: t.TempDir()}
	native := protocol.SessionSummary{ID: local.ID, Engine: protocol.EngineDesktop}
	merged := d.mergeSession(native, local)
	if got := d.workspaceBoundary(merged); got.path != "" {
		t.Fatalf("a mobile-supplied cwd became a trusted Desktop path: %+v", got)
	}
}
