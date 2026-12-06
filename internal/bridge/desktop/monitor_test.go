package desktop

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestMonitorApprovalDisappearanceAndIdleResolveOnlyActiveIDs(t *testing.T) {
	client := New(t.TempDir())
	const id = "approval-session"
	const item = `{"status":"CORTEX_STEP_STATUS_WAITING","stepIndex":9,"requestedInteraction":{"permission":{"resource":{"action":"read","target":"workspace"}}}}`
	var trajectory atomic.Value
	trajectory.Store(`{"trajectory":{"trajectoryId":"fixture","steps":[` + item + "," + item + `]}}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case languageService + "GetCascadeTrajectory":
			_, _ = io.WriteString(w, trajectory.Load().(string))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_approval.json", server.URL, os.Getpid(), time.Now())
	var events []protocol.TimelineEvent
	m := monitor{client: client, emit: func(event protocol.TimelineEvent) { events = append(events, event) }}
	watched := &watchedSession{}
	poll := func() {
		watched.lastInteractionPoll = time.Time{}
		m.pollInteractions(t.Context(), id, watched)
	}
	poll()
	poll()
	trajectory.Store(`{"trajectory":{"trajectoryId":"fixture","steps":[]}}`)
	poll()
	poll()
	if len(events) != 2 || events[0].Type != protocol.EventPermissionRequest ||
		events[1].Type != protocol.EventPermissionResponse || events[0].PermissionID != events[1].PermissionID {
		t.Fatalf("duplicate or stale approval events: %+v", events)
	}
	trajectory.Store(`{"trajectory":{"trajectoryId":"next","steps":[` + item + `]}}`)
	poll()
	m.clearInteractions(id, watched)
	if len(events) != 4 || len(watched.interactionIDs) != 0 ||
		events[3].Type != protocol.EventPermissionResponse || events[2].PermissionID != events[3].PermissionID {
		t.Fatalf("idle cleanup left pending approvals: %+v", events)
	}
}

func TestMonitorEmitsQueuedDesktopInputOnceThenReadsItsCompletedStep(t *testing.T) {
	const id = "desktop-queued-input"
	client := New(t.TempDir())
	var trajectory atomic.Value
	trajectory.Store(`{"trajectory":{"trajectoryId":"fixture","steps":[
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","userInput":{"items":[{"text":"prior"}]}},
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_QUEUED","stepIndex":5,
		"metadata":{"createdAt":"2026-12-06T08:01:02Z"},"userInput":{"items":[{"text":"<USER_REQUEST> continue </USER_REQUEST>"}],
		"media":[{"mimeType":"image/png","uri":"file:///fixture.png"}]}}
	]}}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationService + "ListConversations":
			fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation(id, "RUN_STATE_RUNNING", "{}"))
		case languageService + "GetCascadeTrajectory":
			_, _ = io.WriteString(w, trajectory.Load().(string))
		default:
			t.Errorf("unexpected route: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_queued.json", server.URL, os.Getpid(), time.Now())
	path, err := client.transcriptPath(id)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var messages []protocol.TimelineEvent
	watcher := monitor{client: client, watching: make(map[string]*watchedSession), emit: func(event protocol.TimelineEvent) {
		if event.Type == protocol.EventUserMessage {
			messages = append(messages, event)
		} else if event.Type == protocol.EventPermissionResponse || event.Type == protocol.EventError {
			t.Errorf("unexpected event while observing a queued prompt: %+v", event)
		}
	}}
	watcher.poll(t.Context())
	watched := watcher.watching[id]
	if watched == nil {
		t.Fatal("running conversation was not watched")
	}
	watched.lastInteractionPoll = time.Time{}
	watcher.poll(t.Context())
	if len(messages) != 1 || watched.hasStepIndex || watched.maxStepIndex != 0 {
		t.Fatalf("queue repeated or moved the transcript cursor: %+v, cursor %d", messages, watched.maxStepIndex)
	}
	var data protocol.UserMessageData
	queued := messages[0]
	if queued.Status != "queued" || queued.StepIndex == nil || *queued.StepIndex != 5 || queued.Text != "continue" ||
		json.Unmarshal(queued.Data, &data) != nil || len(data.Attachments) != 1 || data.Attachments[0].Name != "fixture.png" {
		t.Fatalf("unexpected queued message: %+v, attachments %+v", queued, data.Attachments)
	}
	appendTranscript(t, path, []byte(`{"step_index":5,"type":"USER_INPUT","status":"DONE","content":"continue","media":[{"mime_type":"image/png","uri":"file:///fixture.png"}]}`+"\n"))
	trajectory.Store(`{"trajectory":{"trajectoryId":"fixture","steps":[
		{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","stepIndex":5,"userInput":{"items":[{"text":"continue"}]}}
	]}}`)
	watched.lastInteractionPoll = time.Time{}
	watcher.poll(t.Context())
	if len(messages) != 2 || messages[1].Status == "queued" || messages[1].StepIndex == nil ||
		*messages[1].StepIndex != 5 || !watched.hasStepIndex || watched.maxStepIndex != 5 {
		t.Fatalf("completed input was not emitted independently: %+v, cursor %d", messages, watched.maxStepIndex)
	}
}

func TestMonitorPublishesPermissionPresetAndTitleChanges(t *testing.T) {
	const id = "desktop-metadata"
	client := New(t.TempDir())
	var annotations atomic.Value
	annotations.Store(`{"title":"Initial title","permissionPreset":"AGENT_PERMISSION_PRESET_DEFAULT"}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != conversationService+"ListConversations" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation(id, "RUN_STATE_IDLE", annotations.Load().(string)))
	}))
	defer server.Close()
	writeHub(t, client, "hub_metadata.json", server.URL, os.Getpid(), time.Now())
	var published []protocol.SessionSummary
	watcher := monitor{
		client: client, watching: make(map[string]*watchedSession),
		emit:    func(event protocol.TimelineEvent) { t.Errorf("unexpected timeline event: %+v", event) },
		publish: func(summary protocol.SessionSummary) { published = append(published, summary) },
	}
	watcher.poll(t.Context())
	if len(published) != 0 || watcher.watching[id] == nil || watcher.watching[id].mode != "default" || watcher.watching[id].title != "Initial title" {
		t.Fatalf("initial snapshot published or missed metadata: %+v, %+v", published, watcher.watching[id])
	}
	annotations.Store(`{"title":"Initial title","permissionPreset":"AGENT_PERMISSION_PRESET_AUTO"}`)
	started := time.Now()
	watcher.poll(t.Context())
	watcher.poll(t.Context())
	if len(published) != 1 || published[0].ID != id || published[0].Mode != "auto" || published[0].ApprovalPolicy != protocol.ApprovalAuto || published[0].Title != "Initial title" || published[0].UpdatedAt.Before(started) {
		t.Fatalf("preset change was missed or repeated: %+v", published)
	}
	annotations.Store(`{"title":"Renamed during drain","permissionPreset":"AGENT_PERMISSION_PRESET_TURBO"}`)
	watcher.suppress = func(string, bool) bool { return true }
	watcher.poll(t.Context())
	if len(published) != 1 {
		t.Fatalf("metadata published during a suppressed turn: %+v", published)
	}
	watcher.suppress = nil
	watcher.poll(t.Context())
	if len(published) != 2 || published[1].Mode != "turbo" || published[1].Title != "Renamed during drain" {
		t.Fatalf("metadata change was lost after draining: %+v", published)
	}
	annotations.Store(`{"title":"New title only","permissionPreset":"AGENT_PERMISSION_PRESET_TURBO"}`)
	watcher.poll(t.Context())
	if len(published) != 3 || published[2].Mode != "turbo" || published[2].Title != "New title only" {
		t.Fatalf("title-only change was missed: %+v", published)
	}
}
