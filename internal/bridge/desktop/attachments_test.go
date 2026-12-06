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

	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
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
		ID            string                  `json:"cascadeId"`
		Items         []struct{ Text string } `json:"items"`
		Media         []nativeMedia           `json:"media"`
		CascadeConfig json.RawMessage         `json:"cascadeConfig"`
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
	if got, want := request.Items[0].Text, engineprompt.WithAttachments("", attachments[1:]); got != want {
		t.Fatalf("Desktop text = %q, want only the non-inline attachment marker %q", got, want)
	}
	if err := client.SendWithAttachments(ctx, "session", "", attachments[:1]); err != nil {
		t.Fatal(err)
	}
	if imageOnly := <-sent; len(imageOnly.Items) != 1 || imageOnly.Items[0].Text != "" || len(imageOnly.Media) != 1 {
		t.Fatalf("image-only send should keep an empty text item: %+v", imageOnly)
	}
	for _, mode := range []struct{ name, policy string }{
		{"request-review", "CASCADE_COMMANDS_AUTO_EXECUTION_OFF"},
		{"default", ""},
		{"auto", "CASCADE_COMMANDS_AUTO_EXECUTION_AUTO"},
		{"turbo", "CASCADE_COMMANDS_AUTO_EXECUTION_EAGER"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			if err := client.SendWithAttachmentsAndMode(ctx, "session", "hello", nil, mode.name); err != nil {
				t.Fatal(err)
			}
			got := string((<-sent).CascadeConfig)
			var want string
			if mode.policy != "" {
				want = `{"plannerConfig":{"toolConfig":{"runCommand":{"autoCommandConfig":{"autoExecutionPolicy":"` + mode.policy + `"}}}}}`
			}
			if got != want {
				t.Fatalf("Desktop cascadeConfig for %q = %q, want %q", mode.name, got, want)
			}
		})
	}
	path, err := client.transcriptPath("session")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	line := protocol.JSON(map[string]any{
		"type": "USER_INPUT", "content": "<USER_REQUEST>\n" + request.Items[0].Text + "\n</USER_REQUEST>",
		"media": []map[string]string{{"mime_type": "image/png", "uri": "file:///Desktop/media/upload.png"}},
	})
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
		if err := json.Unmarshal(event.Data, &data); err != nil || event.Text != "<USER_REQUEST></USER_REQUEST>" ||
			len(data.Attachments) != 2 || data.Attachments[0] != attachments[1] {
			t.Fatalf("Desktop attachment timeline = %+v, %v", event, err)
		}
		image := data.Attachments[1]
		if image.ID == "" || image.Name != "upload.png" || image.Kind != protocol.AttachmentImage ||
			image.MimeType != "image/png" || image.LocalPath != "" || image.DownloadURL != "" {
			t.Fatalf("Desktop transcript image metadata = %+v", image)
		}
	}
}

func TestDesktopTranscriptMediaWithoutAttachmentMarker(t *testing.T) {
	events, err := transcriptEvents("session", []byte(`{
		"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>What is this?</USER_REQUEST>",
		"media":[{"mime_type":"image/jpeg","uri":"file:///private/folder/example.jpg"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	assertEventTypes(t, events, protocol.EventUserMessage)
	var data protocol.UserMessageData
	if err := json.Unmarshal(events[0].Data, &data); err != nil || len(data.Attachments) != 1 {
		t.Fatalf("Desktop transcript media = %+v, %v", events[0], err)
	}
	ref := data.Attachments[0]
	if ref.ID == "" || ref.Kind != protocol.AttachmentImage || ref.Name != "example.jpg" ||
		ref.MimeType != "image/jpeg" || ref.LocalPath != "" || ref.DownloadURL != "" {
		t.Fatalf("Desktop transcript media metadata = %+v", ref)
	}
}
