package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const fixtureCSRF = "fixture-csrf"

func writeHub(t *testing.T, client *Client, filename, serverURL string, pid int, modified time.Time) {
	t.Helper()
	server, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(server.Port())
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(client.root, "daemon")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, filename)
	if err := os.WriteFile(path, protocol.JSON(hub{PID: pid, HTTPPort: port, Version: "2.38.0", CSRFToken: fixtureCSRF}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func desktopConversation(id, state, annotations string) string {
	return fmt.Sprintf(`{"id":%q,"metadata":{"createTime":"2026-11-27T02:39:18.123Z","projectId":"proj-one"},"annotations":%s,"state":{"runState":%q,"updateTime":"2026-11-29T03:41:18.981Z"}}`, id, annotations, state)
}

func assertBody(t *testing.T, body []byte, expected string) {
	t.Helper()
	var got, want any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Errorf("invalid request JSON: %v", err)
		return
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Errorf("invalid expected JSON: %v", err)
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("request = %s, want %s", body, expected)
	}
}

func TestConversationService(t *testing.T) {
	client := New(t.TempDir())
	var failedProbes atomic.Int32
	unhealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failedProbes.Add(1)
		http.Error(w, "stale token", http.StatusForbidden)
	}))
	defer unhealthy.Close()

	first := desktopConversation("conversation-one", "RUN_STATE_RUNNING", `{"title":"中文 session","archived":true,"pinned":true}`)
	second := desktopConversation("conversation-two", "RUN_STATE_IDLE", `{"title":"Other"}`)
	updated := desktopConversation("conversation-one", "RUN_STATE_RUNNING", `{"title":"Updated","pinned":true}`)
	projectPath := t.TempDir()
	uri := filepath.ToSlash(projectPath)
	if !strings.HasPrefix(uri, "/") {
		uri = "/" + uri
	}
	folder := (&url.URL{Scheme: "file", Path: uri}).String()
	var calls atomic.Int32
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.Header.Get("Connect-Protocol-Version") != "1" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("x-antigravity-csrf-token") != fixtureCSRF {
			t.Error("missing Desktop Connect request requirements")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case languageService + "ListProjects":
			assertBody(t, body, `{}`)
			io.WriteString(w, `{"projectIds":["outside-of-project","proj-one"]}`)
		case languageService + "ReadProjects":
			assertBody(t, body, `{"ids":["outside-of-project","proj-one"]}`)
			fmt.Fprintf(w, `{"projects":[{"id":"outside-of-project","name":"Outside of Project"},{"id":"proj-one","name":"Real Project Display Name","projectResources":{"resources":[{"folderUri":%q}]}}]}`, folder)
		case conversationService + "ListConversations":
			if strings.Contains(string(body), `"pageToken"`) {
				assertBody(t, body, `{"pageSize":50,"includeArchived":false,"pageToken":"next"}`)
				fmt.Fprintf(w, `{"conversations":[%s]}`, second)
			} else {
				assertBody(t, body, `{"pageSize":50,"includeArchived":false}`)
				fmt.Fprintf(w, `{"conversations":[%s],"nextPageToken":"next"}`, first)
			}
		case conversationService + "GetConversation":
			if strings.Contains(string(body), `"missing"`) {
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"code":"not_found","message":"conversation missing"}`)
				return
			}
			assertBody(t, body, `{"conversationId":"conversation-one"}`)
			io.WriteString(w, first)
		case conversationService + "CreateConversation":
			assertBody(t, body, `{"title":"Created","model":"model-one","projectId":"proj-one","environmentId":"env-one"}`)
			fmt.Fprintf(w, `{"conversation":%s}`, second)
		case conversationService + "UpdateConversation":
			assertBody(t, body, `{"conversationId":"conversation-one","annotations":{"title":"Updated","archived":false,"pinned":true}}`)
			io.WriteString(w, updated)
		case conversationService + "DeleteConversation":
			assertBody(t, body, `{"conversationId":"conversation-one"}`)
			io.WriteString(w, `{}`)
		case languageService + "SendUserCascadeMessage":
			assertBody(t, body, `{"cascadeId":"conversation-one","items":[{"text":"中文 prompt"}]}`)
			io.WriteString(w, `{}`)
		case languageService + "CancelCascadeInvocation":
			assertBody(t, body, `{"cascadeId":"conversation-one"}`)
			io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer healthy.Close()

	now := time.Now()
	writeHub(t, client, "hub_healthy.json", healthy.URL, os.Getpid(), now.Add(-2*time.Minute))
	writeHub(t, client, "hub_stale.json", unhealthy.URL, os.Getpid(), now.Add(-time.Minute))
	writeHub(t, client, "hub_dead.json", unhealthy.URL, 0, now)
	ctx := context.Background()
	if err := client.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if got := failedProbes.Load(); got != 1 {
		t.Fatalf("queried %d stale candidates, want 1", got)
	}
	sessions, err := client.List(ctx)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("List: %v, %v", sessions, err)
	}
	if got := sessions[0]; got.Status != protocol.StatusRunning || got.Title != "中文 session" || got.Engine != protocol.EngineDesktop ||
		got.ProjectID != "proj-one" || got.ProjectName != "Real Project Display Name" || got.CWD != projectPath ||
		!got.Archived || got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Errorf("unexpected running session: %+v", got)
	}
	if got := sessions[1]; got.Status != protocol.StatusIdle || got.ID != "conversation-two" {
		t.Errorf("unexpected idle session: %+v", got)
	}
	projects, err := client.Projects(ctx)
	if err != nil || len(projects) != 1 || projects[0].ID != "proj-one" || projects[0].Path != projectPath {
		t.Fatalf("Projects = %+v, %v", projects, err)
	}
	if got, err := client.Get(ctx, "conversation-one"); err != nil || got.ID != "conversation-one" {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if _, err := client.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Get = %v, want ErrNotFound", err)
	}
	if got, err := client.Create(ctx, protocol.SessionCreate{Title: "Created", Model: "model-one", ProjectID: "proj-one", EnvironmentID: "env-one"}); err != nil || got.ID != "conversation-two" || got.Model != "model-one" {
		t.Fatalf("Create = %+v, %v", got, err)
	}
	title, archive := "Updated", false
	if got, err := client.Update(ctx, "conversation-one", protocol.SessionUpdate{Title: &title, Archived: &archive}); err != nil || got.Title != title || got.Archived {
		t.Fatalf("Update = %+v, %v", got, err)
	}
	if err := client.Send(ctx, "conversation-one", "中文 prompt"); err != nil {
		t.Fatal(err)
	}
	if err := client.Cancel(ctx, "conversation-one"); err != nil {
		t.Fatal(err)
	}
	if err := client.Delete(ctx, "conversation-one"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(ctx, "../outside"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Get accepted invalid ID: %v", err)
	}
	if _, err := client.History(`C:\outside`, 4); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("History accepted a filesystem path: %v", err)
	}
	if got := calls.Load(); got != 13 {
		t.Errorf("healthy hub received %d calls, want 13", got)
	}
}

func TestDesktopProjectFallback(t *testing.T) {
	var outside conversation
	outside.Metadata.ProjectID = outsideProject
	if summary := outside.summary(); summary.ProjectID != "" || summary.ProjectName != "" || summary.CWD != "" {
		t.Errorf("outside-of-project was not normalized: %+v", summary)
	}
	outside.Metadata.ProjectID = "unknown-project"
	if summary := applyProject(outside.summary(), nil); summary.ProjectID != "unknown-project" || summary.ProjectName != "" {
		t.Errorf("unknown referenced project was lost: %+v", summary)
	}
	if path := projectFolder("https://example.test/project"); path != "" {
		t.Errorf("remote URL exposed as a local workspace path: %q", path)
	}
}

func TestSetPermissionPreset(t *testing.T) {
	for _, test := range []struct{ mode, preset string }{
		{"request-review", "AGENT_PERMISSION_PRESET_REQUEST_REVIEW"},
		{"default", "AGENT_PERMISSION_PRESET_DEFAULT"},
		{"auto", "AGENT_PERMISSION_PRESET_AUTO"},
		{"turbo", "AGENT_PERMISSION_PRESET_TURBO"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			client := New(t.TempDir())
			var updated atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case conversationService + "ListConversations":
					io.WriteString(w, `{"conversations":[]}`)
				case languageService + "UpdateConversationAnnotations":
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read preset request: %v", err)
						return
					}
					assertBody(t, body, fmt.Sprintf(`{"cascadeId":"session","annotations":{"permissionPreset":%q},"mergeAnnotations":true}`, test.preset))
					updated.Store(true)
					io.WriteString(w, `{}`)
				case conversationService + "GetConversation":
					if !updated.Load() {
						t.Error("conversation read before updating the preset")
					}
					fmt.Fprintf(w, `{"id":"session","annotations":{"title":"preserved","permissionPreset":%q}}`, test.preset)
				default:
					t.Errorf("unexpected Desktop route: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			writeHub(t, client, "hub_preset.json", server.URL, os.Getpid(), time.Now())
			if err := client.SetPermissionPreset(t.Context(), "session", test.mode); err != nil {
				t.Fatal(err)
			}
			summary, err := client.Get(t.Context(), "session")
			if err != nil || summary.Mode != test.mode || summary.Title != "preserved" {
				t.Fatalf("Desktop summary = %+v, %v", summary, err)
			}
		})
	}
}

func TestDiscoveryRecoversFromRestart(t *testing.T) {
	client := New(t.TempDir())
	initial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{}`)
	}))
	writeHub(t, client, "hub_initial.json", initial.URL, os.Getpid(), time.Now().Add(-time.Minute))
	if err := client.Health(context.Background()); err != nil {
		initial.Close()
		t.Fatal(err)
	}
	initial.Close()
	newHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation("new-conversation", "RUN_STATE_IDLE", `{}`))
	}))
	defer newHub.Close()
	writeHub(t, client, "hub_replacement.json", newHub.URL, os.Getpid(), time.Now())
	sessions, err := client.List(context.Background())
	if err != nil || len(sessions) != 1 || sessions[0].ID != "new-conversation" {
		t.Fatalf("List after hub restart = %v, %v", sessions, err)
	}
}
