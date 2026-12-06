package desktop

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestDesktopAttachmentForwardingAndHistory(t *testing.T) {
	client := New(t.TempDir())
	file := filepath.Join(t.TempDir(), "upload.png")
	if err := os.WriteFile(file, []byte{1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	attachments := []protocol.AttachmentRef{{ID: "image-1", Name: "upload.png", MimeType: "image/png", Size: 3,
		Kind: protocol.AttachmentImage, LocalPath: file}, {ID: "file-1", Name: "report.pdf", MimeType: "application/pdf", Size: 20,
		Kind: protocol.AttachmentFile, LocalPath: filepath.Join(t.TempDir(), "report.pdf")}}
	type nativeMedia struct {
		MimeType    string `json:"mimeType"`
		InlineData  []byte `json:"inlineData"`
		DisplayName string `json:"displayName"`
	}
	type nativeRequest struct {
		ID    string                  `json:"cascadeId"`
		Items []struct{ Text string } `json:"items"`
		Media []nativeMedia           `json:"media"`
	}
	sent := make(chan nativeRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationService + "ListConversations":
			io.WriteString(w, `{"conversations":[{"id":"session","state":{"runState":"RUN_STATE_IDLE"}}]}`)
		case languageService + "SendUserCascadeMessage":
			var request nativeRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode Desktop send: %v", err)
				http.Error(w, "bad send", http.StatusBadRequest)
				return
			}
			sent <- request
			io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected Desktop route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_attach.json", server.URL, os.Getpid(), time.Now())
	ctx := context.Background()
	var events []protocol.TimelineEvent
	watcher := monitor{client: client, emit: func(event protocol.TimelineEvent) { events = append(events, event) }, watching: make(map[string]*watchedSession)}
	watcher.poll(ctx)
	if err := client.SendWithAttachments(ctx, "session", "", attachments); err != nil {
		t.Fatal(err)
	}
	request := <-sent
	if request.ID != "session" || len(request.Items) != 1 || len(request.Media) != 1 {
		t.Fatalf("unexpected Desktop attachment request: %+v", request)
	}
	if got, want := request.Media[0], (nativeMedia{MimeType: "image/png", InlineData: []byte{1, 2, 3}, DisplayName: "upload.png"}); !reflect.DeepEqual(got, want) {
		t.Errorf("native Desktop image = %+v, want %+v", got, want)
	}
	path, err := client.transcriptPath("session")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	line := protocol.JSON(map[string]any{"type": "USER_INPUT", "content": request.Items[0].Text})
	if err := os.WriteFile(path, append(line, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	watcher.poll(ctx)
	history, err := client.History("session", 10)
	if err != nil {
		t.Fatal(err)
	}
	assertEventTypes(t, events, protocol.EventUserMessage)
	assertEventTypes(t, history, protocol.EventUserMessage)
	for _, event := range []protocol.TimelineEvent{events[0], history[0]} {
		var data protocol.UserMessageData
		if err := json.Unmarshal(event.Data, &data); err != nil || event.Text != "" || !reflect.DeepEqual(data.Attachments, attachments) {
			t.Fatalf("Desktop attachment timeline = %+v, %v", event, err)
		}
	}
}
