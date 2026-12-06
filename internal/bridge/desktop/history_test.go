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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestHistoryPageSkipsDamagedLinesAndPagesBackward(t *testing.T) {
	client := New(t.TempDir())
	path, err := client.transcriptPath("old-session")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	rows := strings.Join([]string{
		`{"type":"USER_INPUT","step_index":0,"content":"first"}`,
		`{"missing":"type"}`,
		`{broken JSON`,
		strings.Repeat("x", maxStepBytes+1),
		`{"type":"PLANNER_RESPONSE","step_index":1,"content":"second"}`,
		`{"type":"USER_INPUT","step_index":2,"content":"third"}`,
		`{"type":"PLANNER_RESPONSE","step_index":3,"content":"fourth"}`,
	}, "\n")
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}

	at := 3
	pastEnd := 100
	negative := -1
	for _, test := range []struct {
		name   string
		before *int
		want   []string
		next   int
	}{
		{"latest", nil, []string{"third", "fourth"}, 2},
		{"older", &at, []string{"second", "third"}, 1},
		{"past end", &pastEnd, []string{"third", "fourth"}, 2},
		{"negative", &negative, nil, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			history, more, next, err := client.HistoryPage("old-session", 2, test.before)
			if err != nil {
				t.Fatal(err)
			}
			var texts []string
			for _, event := range history {
				texts = append(texts, event.Text)
			}
			if !slices.Equal(texts, test.want) || more != (test.next > 0) ||
				(test.next > 0 && (next == nil || *next != test.next)) || (test.next == 0 && next != nil) {
				t.Fatalf("history=%v, more=%t, next=%v", texts, more, next)
			}
		})
	}
}

func TestHistoryPageFallsBackToStreamingTrajectory(t *testing.T) {
	client := New(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case languageService + "GetCascadeTrajectory":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read trajectory request: %v", err)
			}
			assertBody(t, body, `{"cascadeId":"older"}`)
			_, _ = io.WriteString(w, `{"trajectory":{"steps":[{"padding":[`)
			for i := 0; i < maxResponseBytes/32768+1; i++ {
				_, _ = fmt.Fprintf(w, "%q,", strings.Repeat("x", 32768))
			}
			_, _ = io.WriteString(w, `null]},{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","userInput":{"items":[{"text":"old prompt"}]}},
				{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_CLEARED","plannerResponse":{"response":"old answer"}},
				{"type":"CORTEX_STEP_TYPE_VIEW_FILE","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"read-1","name":"view_file","argumentsJson":"{}"}}},
				{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_RUNNING","plannerResponse":{"response":"do not show yet"}}]}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_history.json", server.URL, os.Getpid(), time.Now())

	history, more, next, err := client.HistoryPage("older", 2, nil)
	if err != nil || len(history) != 2 || !more || next == nil || *next != 1 {
		t.Fatalf("latest trajectory page = %+v, more=%t, next=%v, err=%v", history, more, next, err)
	}
	assertEventTypes(t, history, protocol.EventTextDelta, protocol.EventToolCall)
	if history[0].Text != "old answer" || history[1].ToolCallID != "read-1" {
		t.Fatalf("trajectory mapping = %+v", history)
	}
	history, more, next, err = client.HistoryPage("older", 2, next)
	if err != nil || len(history) != 1 || history[0].Text != "old prompt" || more || next != nil {
		t.Fatalf("older trajectory page = %+v, more=%t, next=%v, err=%v", history, more, next, err)
	}
}

func TestDesktopFinishMarksCancelledAndFailedRuns(t *testing.T) {
	now := time.Now().UTC()
	for _, test := range []struct {
		name      string
		marker    time.Time
		terminal  string
		cancelled bool
		status    string
	}{
		{name: "confirmed cancellation before monitor sees the same run", marker: now.Add(time.Second), cancelled: true, status: protocol.StatusIdle},
		{name: "stale idle cancellation before next run", marker: now.Add(-time.Second), status: protocol.StatusIdle},
		{name: "observed Desktop cancellation", terminal: "cancelled", cancelled: true, status: protocol.StatusIdle},
		{name: "observed Desktop failure", terminal: "error", status: protocol.StatusError},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New(t.TempDir())
			if !test.marker.IsZero() {
				client.cancelledRuns = map[string]time.Time{"session": test.marker}
			}
			var emitted []protocol.TimelineEvent
			m := monitor{client: client, emit: func(event protocol.TimelineEvent) { emitted = append(emitted, event) }}
			var item conversation
			item.ID = "session"
			item.State.RunState, item.State.UpdateTime = "RUN_STATE_RUNNING", now
			watched := &watchedSession{}
			m.changeState(context.Background(), item, watched)
			watched.terminalOutcome = test.terminal
			item.State.RunState, item.State.UpdateTime = "RUN_STATE_IDLE", now.Add(2*time.Second)
			m.changeState(context.Background(), item, watched)
			assertEventTypes(t, emitted, protocol.EventStatusChange, protocol.EventStatusChange, protocol.EventDone)
			for _, event := range emitted[1:] {
				var metadata map[string]string
				if err := json.Unmarshal(event.Data, &metadata); err != nil {
					t.Fatal(err)
				}
				if event.Status != test.status || (metadata["stopReason"] == "cancelled") != test.cancelled {
					t.Fatalf("finish event = %+v, metadata=%v", event, metadata)
				}
			}
		})
	}
}
