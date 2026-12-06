package service

import (
	"encoding/json"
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

	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	testConversationService = "/product.v1.ConversationService/"
	testLanguageService     = "/exa.language_server_pb.LanguageServerService/"
)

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

func TestModelsListFallsBackToDesktop(t *testing.T) {
	home := t.TempDir()
	client := newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testLanguageService + "GetAvailableModels":
			_, _ = io.WriteString(w, `{"response":{"models":{"model-high":{"displayName":"Model (High)"}}}}`)
		default:
			http.NotFound(w, req)
		}
	})
	manager, err := acp.New(acp.Config{Command: filepath.Join(home, "missing-agy")})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	d := &daemon{acp: manager, desktop: client}
	result, err := d.dispatch(t.Context(), protocol.Envelope{Method: protocol.MethodModelsList})
	want := protocol.ModelInfo{ID: "model-high", Name: "Model (High)", Engine: protocol.EngineDesktop}
	if list, ok := result.(protocol.ModelList); err != nil || !ok || len(list.Models) != 1 || list.Models[0] != want {
		t.Fatalf("models.list fallback = %+v, %v; want %+v", result, err, want)
	}
}

func TestCreateUsesDesktopProjectForMatchingWorkspace(t *testing.T) {
	const id, projectID = "native-create", "project-for-workspace"
	const title, model, environment, prompt = "Phone task", "model-high", "env-1", "Initial prompt from phone"
	home, workspace := t.TempDir(), t.TempDir()
	path := filepath.ToSlash(workspace)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	folderURI := (&url.URL{Scheme: "file", Path: path}).String()
	var creates, sends atomic.Int32
	client := newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case testConversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case testLanguageService + "ListProjects":
			_, _ = fmt.Fprintf(w, `{"projectIds":[%q]}`, projectID)
		case testLanguageService + "ReadProjects":
			_, _ = fmt.Fprintf(w, `{"projects":[{"id":%q,"name":"Desktop workspace","projectResources":{"resources":[{"folderUri":%q}]}}]}`, projectID, folderURI)
		case testConversationService + "CreateConversation":
			creates.Add(1)
			var got protocol.SessionCreate
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ProjectID != projectID ||
				got.Title != title || got.Model != model || got.EnvironmentID != environment || got.CWD != "" || got.ApprovalPolicy != "" {
				t.Errorf("unexpected Desktop create request: %+v, %v", got, err)
			}
			_, _ = fmt.Fprintf(w, `{"conversation":{"id":%q,"metadata":{"projectId":%q},"annotations":{"title":%q}}}`, id, projectID, title)
		case testLanguageService + "SendUserCascadeMessage":
			sends.Add(1)
			assertDesktopPrompt(t, req, id, prompt)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	})
	manager, started := newRoutingACPManager(t)
	d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard), errors: io.Discard,
		workspaces: []protocol.WorkspaceInfo{{Path: workspace}}}
	cwd := filepath.ToSlash(workspace) + "/."
	if runtime.GOOS == "windows" {
		cwd = strings.ToUpper(cwd)
	}
	for _, tc := range []struct{ name, cwd string }{
		{name: "host default workspace"},
		{name: "explicit workspace", cwd: cwd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := protocol.SessionCreate{CWD: tc.cwd, Title: title, Model: model, EnvironmentID: environment,
				ApprovalPolicy: protocol.ApprovalAsk, Prompt: prompt}
			wantCreates, wantSends := creates.Load()+1, sends.Load()+1
			summary, err := d.create(t.Context(), protocol.Envelope{Data: protocol.JSON(input)})
			if err != nil || summary.ID != id || summary.Engine != protocol.EngineDesktop || summary.ProjectID != projectID ||
				summary.CWD != workspace || summary.InitialPromptError != "" || creates.Load() != wantCreates || sends.Load() != wantSends {
				t.Fatalf("native create = %+v, %v; Desktop creates=%d, sends=%d", summary, err, creates.Load(), sends.Load())
			}
			if cached := d.cachedDesktop(id); cached.ID != id || cached.ProjectID != projectID {
				t.Fatalf("Desktop session missing from catalog: %+v", cached)
			}
			if event, ok := d.pending.pop(); !ok || event.Method != protocol.MethodSessionStatus || event.SessionID != id {
				t.Fatalf("Desktop summary event missing: %+v", event)
			}
		})
	}
	assertACPDidNotStart(t, started)
}

func TestCreateKeepsACPOverrides(t *testing.T) {
	for _, tc := range []struct {
		name     string
		engine   protocol.Engine
		mode     string
		approval protocol.ApprovalPolicy
	}{
		{name: "plan mode", mode: "plan", approval: protocol.ApprovalAsk},
		{name: "auto approval", approval: protocol.ApprovalAuto},
		{name: "explicit ACP engine", engine: protocol.EngineACP, approval: protocol.ApprovalAsk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, workspace := t.TempDir(), t.TempDir()
			client := newDesktopTestClient(t, home, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case testConversationService + "ListConversations":
					_, _ = io.WriteString(w, `{"conversations":[]}`)
				case testConversationService + "GetConversation":
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"code":"not_found"}`)
				default:
					t.Errorf("ACP override used Desktop route %s", req.URL.Path)
					http.NotFound(w, req)
				}
			})
			manager, started := newRoutingACPManager(t)
			d := &daemon{desktop: client, acp: manager, pending: newEventQueue(io.Discard), errors: io.Discard,
				workspaces: []protocol.WorkspaceInfo{{Path: workspace}}}
			input := protocol.SessionCreate{CWD: workspace, Engine: tc.engine, Mode: tc.mode, ApprovalPolicy: tc.approval}
			summary, err := d.create(t.Context(), protocol.Envelope{Data: protocol.JSON(input)})
			if err != nil || summary.ID != routingFixtureSessionID || summary.Engine != protocol.EngineACP ||
				summary.ApprovalPolicy != tc.approval || (tc.mode != "" && summary.Mode != tc.mode) {
				t.Fatalf("ACP create = %+v, %v", summary, err)
			}
			if _, err := os.Stat(started); err != nil {
				t.Fatalf("ACP process did not start: %v", err)
			}
		})
	}
}

func assertDesktopPrompt(t *testing.T, req *http.Request, id, text string) {
	t.Helper()
	var got struct {
		ID    string `json:"cascadeId"`
		Items []struct {
			Text string `json:"text"`
		} `json:"items"`
	}
	if err := json.NewDecoder(req.Body).Decode(&got); err != nil || got.ID != id || len(got.Items) != 1 || got.Items[0].Text != text {
		t.Errorf("unexpected Desktop prompt request: %+v, %v", got, err)
	}
}
