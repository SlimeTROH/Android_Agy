package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/internal/bridge/screen"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	testConversationService = "/product.v1.ConversationService/"
	testLanguageService     = "/exa.language_server_pb.LanguageServerService/"
)

func TestHostScreenshotDispatch(t *testing.T) {
	input := protocol.HostScreenshotRequest{Display: 1, MaxWidth: 1280, Quality: 70}
	want := protocol.HostScreenshotResponse{
		MimeType: "image/jpeg", Width: 1280, Height: 720, Display: 1, DisplayCount: 2,
		SizeBytes: 3, CapturedAt: time.Unix(1700000000, 0).UTC(), DataBase64: "AQID",
	}
	for _, test := range []struct {
		name string
		err  error
		code string
	}{
		{name: "capture"},
		{name: "locked", err: fmt.Errorf("capture: %w", screen.ErrScreenLocked), code: protocol.CodeUnavailable},
		{name: "unsupported platform", err: screen.ErrUnsupported, code: protocol.CodeUnsupported},
		{name: "invalid display", err: screen.ErrInvalidDisplay, code: protocol.CodeBadRequest},
		{name: "internal error", err: errors.New("capture failed"), code: protocol.CodeInternal},
	} {
		t.Run(test.name, func(t *testing.T) {
			called := false
			bridge := &daemon{captureScreenshot: func(got protocol.HostScreenshotRequest) (protocol.HostScreenshotResponse, error) {
				called = true
				if got != input {
					t.Fatalf("capture request = %+v, want %+v", got, input)
				}
				return want, test.err
			}}
			request := protocol.Envelope{Method: protocol.MethodHostScreenshot, ID: "shot", Data: protocol.JSON(input)}
			reply := bridge.execute(t.Context(), request)
			if !called || reply.ID != request.ID {
				t.Fatalf("screenshot dispatcher response = %+v", reply)
			}
			if test.err != nil {
				if reply.Error == nil || reply.Error.Code != test.code {
					t.Fatalf("screenshot error = %+v, want %s", reply.Error, test.code)
				}
				if test.code == protocol.CodeUnavailable && reply.Error.Message != "PC 当前处于锁屏或熄屏状态，无法截屏" {
					t.Fatalf("lock-screen message = %q", reply.Error.Message)
				}
				return
			}
			var got protocol.HostScreenshotResponse
			if err := json.Unmarshal(reply.Data, &got); err != nil || got != want {
				t.Fatalf("screenshot response = %+v, err = %v, want %+v", got, err, want)
			}
		})
	}
}

func newDesktopTestClient(t *testing.T, home string, handler http.HandlerFunc) *desktop.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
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
	return desktop.New(home)
}

func TestModelsListPrefersDesktop(t *testing.T) {
	for _, tc := range []struct {
		name, models string
		want         protocol.ModelInfo
	}{
		{name: "Desktop catalog", models: `{"model-high":{"displayName":"Model (High)"}}`,
			want: protocol.ModelInfo{ID: "model-high", Name: "Model (High)", Engine: protocol.EngineDesktop}},
		{name: "empty catalog", models: `{}`, want: protocol.ModelInfo{ID: "model-acp", Name: "ACP Model", Engine: protocol.EngineACP}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDesktopTestClient(t, t.TempDir(), func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case testConversationService + "ListConversations":
					_, _ = io.WriteString(w, `{"conversations":[]}`)
				case testLanguageService + "GetAvailableModels":
					_, _ = fmt.Fprintf(w, `{"response":{"models":%s}}`, tc.models)
				default:
					http.NotFound(w, req)
				}
			})
			manager, started := newRoutingACPManager(t)
			d := &daemon{acp: manager, desktop: client}
			result, err := d.dispatch(t.Context(), protocol.Envelope{Method: protocol.MethodModelsList})
			if list, ok := result.(protocol.ModelList); err != nil || !ok || len(list.Models) != 1 || list.Models[0] != tc.want {
				t.Fatalf("models.list = %+v, %v; want %+v", result, err, tc.want)
			}
			if tc.want.Engine == protocol.EngineDesktop {
				assertACPDidNotStart(t, started)
			} else if _, err := os.Stat(started); err != nil {
				t.Fatalf("ACP model lookup did not start: %v", err)
			}
		})
	}
}

func TestCreateUsesDesktopProjectForMatchingWorkspace(t *testing.T) {
	const id, projectID = "native-create", "project-for-workspace"
	const title, environment, prompt = "Phone task", "env-1", "Initial prompt from phone"
	workspace := t.TempDir()
	path := filepath.ToSlash(workspace)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	folderURI := (&url.URL{Scheme: "file", Path: path}).String()
	cwd := filepath.ToSlash(workspace) + "/."
	if runtime.GOOS == "windows" {
		cwd = strings.ToUpper(cwd)
	}
	for _, tc := range []struct {
		name, cwd, mode, model, effort, wantModel, wantEffort string
		approval                                              protocol.ApprovalPolicy
		wantProject, wantCWD, wantMode, wantPreset            string
	}{
		{name: "workspace-less", model: "model-high", wantModel: "model-high", wantEffort: "high", wantMode: "default"},
		{name: "explicit workspace", cwd: cwd, mode: "turbo", model: "model-high", wantModel: "model-high",
			wantProject: projectID, wantCWD: workspace, wantEffort: "high",
			wantMode: "turbo", wantPreset: "AGENT_PERMISSION_PRESET_TURBO"},
		{name: "effort selects native variant", model: "model-low", effort: "HIGH", wantModel: "model-high",
			wantEffort: "high", wantMode: "default"},
		{name: "effort without a model", effort: "high", wantMode: "default"},
		{name: "automatic approval uses turbo", approval: protocol.ApprovalAuto,
			wantMode: "turbo", wantPreset: "AGENT_PERMISSION_PRESET_TURBO"},
		{name: "explicit mode overrides automatic approval", mode: "request-review", approval: protocol.ApprovalAuto,
			wantMode: "request-review", wantPreset: "AGENT_PERMISSION_PRESET_REQUEST_REVIEW"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var creates, sends, presets atomic.Int32
			var wantPresetCalls int32
			if tc.wantPreset != "" {
				wantPresetCalls = 1
			}
			client := newDesktopTestClient(t, t.TempDir(), func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case testConversationService + "ListConversations":
					_, _ = io.WriteString(w, `{"conversations":[]}`)
				case testLanguageService + "ListProjects":
					_, _ = fmt.Fprintf(w, `{"projectIds":[%q]}`, projectID)
				case testLanguageService + "ReadProjects":
					_, _ = fmt.Fprintf(w, `{"projects":[{"id":%q,"name":"Desktop workspace","projectResources":{"resources":[{"folderUri":%q}]}}]}`, projectID, folderURI)
				case testLanguageService + "GetAvailableModels":
					_, _ = io.WriteString(w, `{"response":{"models":{
						"model-low":{"displayName":"Model (Low)","model":"MODEL_TEST_LOW"},
						"model-high":{"displayName":"Model (High)","model":"MODEL_TEST_HIGH"}}}}`)
				case testConversationService + "CreateConversation":
					creates.Add(1)
					var got protocol.SessionCreate
					if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ProjectID != tc.wantProject ||
						got.Title != title || got.Model != tc.wantModel || got.EnvironmentID != environment || got.CWD != "" ||
						got.ApprovalPolicy != "" || got.Mode != "" {
						t.Errorf("unexpected Desktop create request: %+v, %v", got, err)
					}
					nativeProject := tc.wantProject
					if nativeProject == "" {
						nativeProject = "outside-of-project"
					}
					_, _ = fmt.Fprintf(w, `{"conversation":{"id":%q,"metadata":{"projectId":%q},"annotations":{"title":%q}}}`, id, nativeProject, title)
				case testLanguageService + "UpdateConversationAnnotations":
					if creates.Load() != 1 || sends.Load() != 0 {
						t.Error("Desktop preset was not set between create and initial send")
					}
					if got := readDesktopPreset(t, req, id); got != tc.wantPreset {
						t.Errorf("Desktop preset = %q, want %q", got, tc.wantPreset)
					}
					presets.Add(1)
					_, _ = io.WriteString(w, `{}`)
				case testLanguageService + "SendUserCascadeMessage":
					if presets.Load() != wantPresetCalls {
						t.Error("Desktop prompt sent before setting the requested preset")
					}
					sends.Add(1)
					var requestedModel string
					if tc.wantModel != "" {
						requestedModel = "MODEL_TEST_HIGH"
					}
					assertDesktopPrompt(t, req, id, prompt, requestedModel)
					_, _ = io.WriteString(w, `{}`)
				default:
					t.Errorf("unexpected Desktop request: %s", req.URL.Path)
					http.NotFound(w, req)
				}
			})
			manager, started := newRoutingACPManager(t)
			d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard), errors: io.Discard,
				workspaces: []protocol.WorkspaceInfo{{Path: workspace}}}
			input := protocol.SessionCreate{CWD: tc.cwd, Mode: tc.mode, Title: title, Model: tc.model, EnvironmentID: environment,
				ApprovalPolicy: tc.approval, Effort: tc.effort, Prompt: prompt}
			summary, err := d.create(t.Context(), protocol.Envelope{Data: protocol.JSON(input)})
			if err != nil || summary.ID != id || summary.Engine != protocol.EngineDesktop || summary.ProjectID != tc.wantProject ||
				summary.CWD != tc.wantCWD || summary.Mode != tc.wantMode || summary.Model != tc.wantModel || summary.Effort != tc.wantEffort ||
				summary.InitialPromptError != "" ||
				creates.Load() != 1 || sends.Load() != 1 {
				t.Fatalf("native create = %+v, %v; Desktop creates=%d, sends=%d", summary, err, creates.Load(), sends.Load())
			}
			if cached := d.cachedDesktop(id); cached.ID != id || cached.ProjectID != tc.wantProject {
				t.Fatalf("Desktop session missing from catalog: %+v", cached)
			}
			if event, ok := d.pending.pop(); !ok || event.Method != protocol.MethodSessionStatus || event.SessionID != id {
				t.Fatalf("Desktop summary event missing: %+v", event)
			}
			assertACPDidNotStart(t, started)
		})
	}
}

func TestCreateKeepsDesktopSessionWhenPresetFails(t *testing.T) {
	const id = "native-create-without-preset"
	client := newDesktopTestClient(t, t.TempDir(), func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testConversationService + "CreateConversation":
			_, _ = fmt.Fprintf(w, `{"conversation":{"id":%q}}`, id)
		case testLanguageService + "UpdateConversationAnnotations":
			if got := readDesktopPreset(t, req, id); got != "AGENT_PERMISSION_PRESET_TURBO" {
				t.Errorf("Desktop preset = %q, want Turbo", got)
			}
			http.Error(w, "permission preset unsupported", http.StatusBadRequest)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard)}
	input := protocol.SessionCreate{Mode: "turbo", Prompt: "Run this in Turbo"}
	summary, err := d.create(t.Context(), protocol.Envelope{Data: protocol.JSON(input)})
	if err != nil || summary.ID != id || summary.Mode == "turbo" || summary.InitialPromptError == "" {
		t.Fatalf("Desktop create after preset error = %+v, %v", summary, err)
	}
	assertACPDidNotStart(t, started)
}

func TestCreateKeepsACPOverrides(t *testing.T) {
	for _, tc := range []struct {
		name, mode, wantMode   string
		engine                 protocol.Engine
		approval, wantApproval protocol.ApprovalPolicy
		customCWD, offline     bool
	}{
		{name: "plan mode", mode: "plan", wantMode: "plan", approval: protocol.ApprovalAsk, wantApproval: protocol.ApprovalAsk},
		{name: "explicit ACP engine", engine: protocol.EngineACP, wantMode: "default", approval: protocol.ApprovalAsk, wantApproval: protocol.ApprovalAsk},
		{name: "unmatched custom workspace", customCWD: true, wantMode: "default",
			approval: protocol.ApprovalAuto, wantApproval: protocol.ApprovalAuto},
		{name: "Desktop offline", offline: true, wantMode: "default", wantApproval: protocol.ApprovalAsk},
		{name: "request review via ACP", engine: protocol.EngineACP, mode: "request-review", wantMode: "default",
			approval: protocol.ApprovalAuto, wantApproval: protocol.ApprovalAsk},
		{name: "turbo via ACP", engine: protocol.EngineACP, mode: "turbo", wantMode: "auto",
			approval: protocol.ApprovalAsk, wantApproval: protocol.ApprovalAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, workspace := t.TempDir(), t.TempDir()
			client := desktop.New(home)
			if !tc.offline {
				client = newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
					switch req.URL.Path {
					case testConversationService + "ListConversations":
						_, _ = io.WriteString(w, `{"conversations":[]}`)
					case testLanguageService + "ListProjects":
						_, _ = io.WriteString(w, `{"projectIds":[]}`)
					case testConversationService + "GetConversation":
						w.WriteHeader(http.StatusNotFound)
						_, _ = io.WriteString(w, `{"code":"not_found"}`)
					default:
						t.Errorf("ACP override used Desktop route %s", req.URL.Path)
						http.NotFound(w, req)
					}
				})
			}
			manager, started := newRoutingACPManager(t)
			d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard), errors: io.Discard,
				workspaces: []protocol.WorkspaceInfo{{Path: workspace}}}
			input := protocol.SessionCreate{Engine: tc.engine, Mode: tc.mode, ApprovalPolicy: tc.approval}
			if tc.customCWD {
				input.CWD = t.TempDir()
			}
			summary, err := d.create(t.Context(), protocol.Envelope{Data: protocol.JSON(input)})
			if err != nil || summary.ID != routingFixtureSessionID || summary.Engine != protocol.EngineACP ||
				summary.ApprovalPolicy != tc.wantApproval || summary.Mode != tc.wantMode {
				t.Fatalf("ACP create = %+v, %v", summary, err)
			}
			if _, err := os.Stat(started); err != nil {
				t.Fatalf("ACP process did not start: %v", err)
			}
		})
	}
}

func TestCreateDoesNotUseACPWhenDesktopProjectLookupFails(t *testing.T) {
	client := newDesktopTestClient(t, t.TempDir(), func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testLanguageService + "ListProjects":
			http.Error(w, "project lookup unavailable", http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager}
	input := protocol.SessionCreate{CWD: t.TempDir()}
	if _, err := d.create(t.Context(), protocol.Envelope{Data: protocol.JSON(input)}); err == nil {
		t.Fatal("expected Desktop project lookup error")
	}
	assertACPDidNotStart(t, started)
}

func readDesktopPreset(t *testing.T, req *http.Request, id string) string {
	t.Helper()
	var got struct {
		ID               string            `json:"cascadeId"`
		Annotations      map[string]string `json:"annotations"`
		MergeAnnotations bool              `json:"mergeAnnotations"`
	}
	preset := ""
	if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ID != id ||
		!got.MergeAnnotations || len(got.Annotations) != 1 {
		t.Errorf("unexpected Desktop preset request: %+v, %v", got, err)
	} else {
		preset = got.Annotations["permissionPreset"]
	}
	return preset
}

func assertDesktopPrompt(t *testing.T, req *http.Request, id, text, model string) {
	t.Helper()
	var got struct {
		ID    string `json:"cascadeId"`
		Items []struct {
			Text string `json:"text"`
		} `json:"items"`
		CascadeConfig *struct {
			PlannerConfig struct {
				ToolConfig     json.RawMessage
				RequestedModel *struct {
					Model string
				}
			}
		} `json:"cascadeConfig"`
	}
	if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ID != id || len(got.Items) != 1 || got.Items[0].Text != text {
		t.Errorf("unexpected Desktop prompt request: %+v, %v", got, err)
		return
	}
	if model == "" {
		if got.CascadeConfig != nil {
			t.Error("default Desktop options sent an explicit cascade config")
		}
		return
	}
	if got.CascadeConfig == nil {
		t.Errorf("Desktop cascade config missing for requestedModel %q", model)
		return
	}
	planner := got.CascadeConfig.PlannerConfig
	if len(planner.ToolConfig) != 0 {
		t.Errorf("Desktop send should not override the annotated permission preset: %s", planner.ToolConfig)
	}
	if planner.RequestedModel == nil || planner.RequestedModel.Model != model {
		t.Errorf("Desktop requested model = %+v, want %q", planner.RequestedModel, model)
	}
}
