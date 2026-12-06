package desktop

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestPendingTrajectoryRetryDiscardsPartialSnapshot(t *testing.T) {
	var pending pendingTrajectory
	// A read-only RPC retry decodes a second response into the same destination.
	incomplete := `{"trajectory":{"trajectoryId":"previous","steps":[{"status":"CORTEX_STEP_STATUS_WAITING","requestedInteraction":{"permission":{}}}`
	if err := pending.decode(strings.NewReader(incomplete)); err == nil {
		t.Fatal("incomplete trajectory was accepted")
	}
	if err := pending.decode(strings.NewReader(`{"trajectory":{"trajectoryId":"current","steps":[]}}`)); err != nil ||
		pending.id != "current" || len(pending.steps) != 0 {
		t.Fatalf("fresh decode retained a stale step: %+v, %v", pending, err)
	}
}

func TestDesktopPendingInteractionsAndResponses(t *testing.T) {
	client := New(t.TempDir())
	const id = "test-session"
	const trajectory = `{
	  "trajectory": {"trajectoryId":"main", "steps":[
	    {"status":"CORTEX_STEP_STATUS_DONE","requestedInteraction":{"permission":{}}},
	    {"status":"CORTEX_STEP_STATUS_WAITING","metadata":{"sourceTrajectoryStepInfo":{"trajectoryId":"child"},
	      "toolCall":{"id":"read","name":"read_file","argumentsJson":"{\"path\":\"report.txt\"}"}},
	      "requestedInteraction":{"permission":{"actionDescription":"Read the report","resource":{"action":"read","target":"report.txt"}}}},
	    {"status":"CORTEX_STEP_STATUS_WAITING","stepIndex":3,"requestedInteraction":{"askQuestion":{"questions":[
	      {"question":"Which version?","isMultiSelect":false,"options":[{"id":"1","text":"Original"},{"id":"2","text":"Revised"}]},
	      {"question":"Anything else?","isMultiSelect":true,"options":[]}
	    ]}}},
	    {"status":"CORTEX_STEP_STATUS_WAITING","stepIndex":4,"requestedInteraction":{"filePermission":{"absolutePathUri":"file:///report.txt"}}},
	    {"status":"CORTEX_STEP_STATUS_WAITING","stepIndex":5,"runCommand":{"commandLine":"echo test"},"requestedInteraction":{"runCommand":{}}}
	  ]}
	}`
	type responseRequest struct {
		ID          string         `json:"cascadeId"`
		Interaction map[string]any `json:"interaction"`
	}
	responses := make(chan responseRequest, 6)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationService + "ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case languageService + "GetCascadeTrajectory":
			var request struct {
				ID string `json:"cascadeId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ID != id {
				t.Errorf("unexpected trajectory request: %+v, %v", request, err)
			}
			_, _ = io.WriteString(w, trajectory)
		case languageService + "HandleCascadeUserInteraction":
			var request responseRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode interaction response: %v", err)
				http.Error(w, "invalid interaction", http.StatusBadRequest)
				return
			}
			responses <- request
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected route: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_interactions.json", server.URL, os.Getpid(), time.Now())

	ctx := t.Context()
	events, err := client.PendingInteractions(ctx, id)
	if err != nil || len(events) != 4 {
		t.Fatalf("pending interactions = %+v, %v", events, err)
	}
	for i, want := range []string{"permission", "ask_question", "file_permission", "run_command"} {
		var data desktopInteraction
		event := events[i]
		if err := json.Unmarshal(event.Data, &data); err != nil || data.Kind != want ||
			event.Engine != protocol.EngineDesktop || event.Type != protocol.EventPermissionRequest || event.StepIndex != nil {
			t.Fatalf("event %d = %+v, decoded data = %+v, error = %v", i, event, data, err)
		}
		if i == 0 && (data.StepIndex != 0 || data.Resource == nil || data.Resource.Target != "report.txt" ||
			len(data.Options) != 3 || data.ToolCall == nil || string(data.ToolCall.Args) != `{"path":"report.txt"}` ||
			event.Title != "Read the report" || event.PermissionID != "desktop:child:0") {
			t.Fatalf("permission presentation = %+v, event %+v", data, event)
		}
	}

	if err := client.RespondInteraction(ctx, id, protocol.PermissionRespond{PermissionID: events[1].PermissionID,
		Decision: protocol.DecisionAllowOnce, Answers: []protocol.AskQuestionAnswer{
			{Question: "Which version?", SelectedOptionIDs: []string{"unlisted"}}, {Question: "Anything else?", Skipped: true},
		}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown answer option error = %v", err)
	}
	for _, tc := range []struct {
		input protocol.PermissionRespond
		want  string
	}{
		{protocol.PermissionRespond{PermissionID: events[0].PermissionID, Decision: protocol.DecisionDeny, Reason: "Do not read"},
			`{"trajectoryId":"child","stepIndex":0,"permission":{"allow":false,"scope":"PERMISSION_SCOPE_ONCE","userDenyInstruction":"Do not read"}}`},
		{protocol.PermissionRespond{PermissionID: events[1].PermissionID, Decision: protocol.DecisionAllowOnce, Answers: []protocol.AskQuestionAnswer{
			{Question: "Which version?", SelectedOptionIDs: []string{"2"}}, {Question: "Anything else?", WriteInResponse: "Use notes"},
		}}, `{"trajectoryId":"main","stepIndex":3,"askQuestion":{"cancelled":false,"responses":[
			{"question":"Which version?","isMultiSelect":false,"options":[{"id":"1","text":"Original"},{"id":"2","text":"Revised"}],"selectedOptionIds":["2"]},
			{"question":"Anything else?","isMultiSelect":true,"options":[],"writeInResponse":"Use notes"}
		]}}`},
		{protocol.PermissionRespond{PermissionID: events[2].PermissionID, Decision: protocol.DecisionAllowSession},
			`{"trajectoryId":"main","stepIndex":4,"filePermission":{"allow":true,"scope":"PERMISSION_SCOPE_CONVERSATION","absolutePathUri":"file:///report.txt"}}`},
		{protocol.PermissionRespond{PermissionID: events[3].PermissionID, Decision: protocol.DecisionAllowOnce},
			`{"trajectoryId":"main","stepIndex":5,"runCommand":{"confirm":true,"proposedCommandLine":"echo test","submittedCommandLine":"echo test"}}`},
	} {
		if err := client.RespondInteraction(ctx, id, tc.input); err != nil {
			t.Fatal(err)
		}
		got := <-responses
		var want map[string]any
		if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
			t.Fatal(err)
		}
		if got.ID != id || !reflect.DeepEqual(got.Interaction, want) {
			t.Fatalf("%s response = %+v, want %s", tc.input.PermissionID, got, tc.want)
		}
	}
	// A snapshot that still shows the answered steps must not reopen them.
	if pending, err := client.PendingInteractions(ctx, id); err != nil || len(pending) != 0 {
		t.Fatalf("answered prompts were reopened: %+v, %v", pending, err)
	}
}
