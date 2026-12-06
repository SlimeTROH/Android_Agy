package desktop

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestDesktopMeasuredUsageAndQuota(t *testing.T) {
	client := New(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-antigravity-csrf-token") != fixtureCSRF {
			t.Error("missing Desktop authorization")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case conversationService + "ListConversations":
			fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation("measured", "RUN_STATE_IDLE", "{}"))
		case languageService + "GetAvailableModels":
			fmt.Fprint(w, `{"response":{"models":{"known-model":{"displayName":"Known Model","maxTokens":1000000,"maxOutputTokens":128000},"unknown-limit":{"maxTokens":-1}}}}`)
		case languageService + "RetrieveUserQuotaSummary":
			fmt.Fprint(w, `{"response":{"groups":[{"displayName":"Model group","buckets":[{"bucketId":"weekly","displayName":"Weekly","window":"weekly","remainingFraction":0,"resetTime":"2026-12-08T06:37:50Z"}]}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeHub(t, client, "hub_usage.json", server.URL, os.Getpid(), time.Now())
	path, err := client.transcriptPath("measured")
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"USER_INPUT","step_index":0,"content":"first"}`,
		`{"type":"PLANNER_RESPONSE","step_index":1,"model":"known-model","content":"first reply","input_tokens":100,"cache_read_tokens":900,"cache_write_tokens":10,"thought_tokens":5,"output_tokens":20,"total_tokens":1035}`,
		`{"type":"CHECKPOINT","step_index":2,"input_tokens":99999,"cache_read_tokens":99999,"output_tokens":99999}`,
		`{"type":"USER_INPUT","step_index":3,"content":"second"}`,
		`{"type":"PLANNER_RESPONSE","step_index":4,"model":"known-model","content":"second reply","input_tokens":80,"cache_read_tokens":20,"output_tokens":10}`,
		`{"type":"PLANNER_RESPONSE","step_index":5,"model":"known-model","content":"continued","input_tokens":50,"cache_read_tokens":50,"output_tokens":20}`,
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	history, err := client.History("measured", 10)
	if err != nil || len(history) != 5 {
		t.Fatalf("history: %+v, %v", history, err)
	}
	first := history[1]
	if first.ModelName != "Known Model" || first.Usage == nil || first.Usage.ContextTokens != 1010 || first.Usage.ContextWindow != 1000000 || first.Usage.CachedWriteTokens != 10 ||
		first.Usage.ThoughtTokens != 5 || first.Usage.TotalTokens != 1035 || *first.InputTokens != 100 || *first.OutputTokens != 20 {
		t.Fatalf("first planner telemetry: %+v; usage %+v", first, first.Usage)
	}
	last := history[4].Usage
	if last == nil || last.ContextTokens != 100 || last.ContextWindow != 1000000 || last.CacheHitPercent == nil || *last.CacheHitPercent != 50 {
		t.Fatalf("history of a planner call with no cache writes: %+v", last)
	}
	ctx := context.Background()
	if known, unknown := client.ModelWindow(ctx, "known-model"), client.ModelWindow(ctx, "unknown-limit"); known != 1000000 || unknown != 0 {
		t.Fatalf("model windows: known=%d, unknown=%d", known, unknown)
	}
	sessions, err := client.List(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("list: %+v, %v", sessions, err)
	}
	session := sessions[0]
	if session.Model != "known-model" || session.ModelName != "Known Model" || session.Usage == nil || session.Usage.TurnCount != 2 {
		t.Fatalf("session telemetry: %+v, usage: %+v", session, session.Usage)
	}
	latest, total := session.Usage.Latest, session.Usage.Cumulative
	if latest.InputTokens != 130 || latest.CachedReadTokens != 70 || latest.OutputTokens != 30 ||
		latest.ContextTokens != 100 || latest.ContextWindow != 1000000 || latest.CacheHitPercent == nil ||
		*latest.CacheHitPercent != 50 || latest.TokensPerSecond != nil || latest.DurationMs != 0 || latest.TotalTokens != 0 {
		t.Fatalf("latest usage: %+v", latest)
	}
	if total.InputTokens != 230 || total.CachedReadTokens != 970 || total.CachedWriteTokens != 10 ||
		total.ThoughtTokens != 5 || total.OutputTokens != 50 || total.TotalTokens != 1035 || total.ContextTokens != 0 ||
		total.CacheHitPercent == nil || math.Abs(*total.CacheHitPercent-970.0/1210*100) > 1e-9 {
		t.Fatalf("cumulative usage: %+v", total)
	}
	quota, err := client.Quota(ctx)
	if err != nil || len(quota.Groups) != 1 || len(quota.Groups[0].Buckets) != 1 {
		t.Fatalf("quota: %+v, %v", quota, err)
	}
	bucket := quota.Groups[0].Buckets[0]
	if bucket.RemainingFraction == nil || *bucket.RemainingFraction != 0 || bucket.ResetTime != "2026-12-08T06:37:50Z" {
		t.Fatalf("quota bucket: %+v", bucket)
	}
	appendTranscript(t, path, []byte(`{"type":"PLANNER_RESPONSE","step_index":6,"output_tokens":8}`+"\n"))
	sessions, err = client.List(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Model != "known-model" || sessions[0].Usage.Latest.ContextWindow != 1000000 {
		t.Fatalf("usage without a model ID lost the model window: %+v, %v", sessions, err)
	}
	latest = sessions[0].Usage.Latest
	if latest.InputTokens != 130 || latest.CachedReadTokens != 70 || latest.OutputTokens != 38 ||
		latest.CacheHitPercent == nil || *latest.CacheHitPercent != 35 {
		t.Fatalf("output-only planner call lost earlier counters: %+v", latest)
	}
	appendTranscript(t, path, []byte(`{"type":"USER_INPUT","step_index":7,"content":"next"}`+"\n"))
	sessions, err = client.List(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Usage.Latest.ContextWindow != 1000000 {
		t.Fatalf("completed usage without a model ID lost the model window: %+v, %v", sessions, err)
	}
	if err := os.WriteFile(path, []byte(lines[0]+"\n"+lines[1]+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sessions, err = client.List(ctx)
	if err != nil || sessions[0].Usage.TurnCount != 1 || sessions[0].Usage.Cumulative.InputTokens != 100 {
		t.Fatalf("transcript rewrite retained stale telemetry: %+v, %v", sessions, err)
	}
}

func TestDesktopCumulativeUsageIncludesActiveTurnOnce(t *testing.T) {
	client := New(t.TempDir())
	path, err := client.transcriptPath("mixed")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"USER_INPUT","step_index":0}`,
		`{"type":"PLANNER_RESPONSE","step_index":1,"input_tokens":100,"cache_read_tokens":60,"cache_write_tokens":20,"output_tokens":10,"total_tokens":110}`,
		`{"type":"USER_INPUT","step_index":2}`,
		`{"type":"PLANNER_RESPONSE","step_index":3,"input_tokens":60,"cache_read_tokens":40,"cache_write_tokens":20,"output_tokens":10,"total_tokens":130}`,
		`{"type":"PLANNER_RESPONSE","step_index":4,"input_tokens":50,"cache_read_tokens":100,"output_tokens":5}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, state := range []struct {
		active bool
		turns  int
	}{{true, 1}, {true, 1}, {false, 2}} {
		_, _, snapshot, current := client.readUsage(ctx, "mixed", state.active, nil)
		if snapshot == nil || snapshot.TurnCount != state.turns || current == nil || current.ContextTokens != 150 {
			t.Fatalf("active=%t expected %d completed turns and latest prompt 150: %+v; %+v", state.active, state.turns, snapshot, current)
		}
		total := snapshot.Cumulative
		if total == nil || total.ContextTokens != 0 || total.CachedReadTokens != 200 || total.CacheHitPercent == nil ||
			math.Abs(*total.CacheHitPercent-200.0/370*100) > 1e-9 {
			t.Fatalf("active=%t expected 200 hits across 370 prompt tokens: %+v", state.active, total)
		}
	}
}

func TestSumCounterPreservesReportedValues(t *testing.T) {
	negative, zero, first, second, total := int64(-1), int64(0), int64(4), int64(8), int64(12)
	for _, tc := range []struct {
		name                 string
		previous, next, want *int64
	}{
		{"absent", nil, nil, nil},
		{"invalid", &negative, nil, nil},
		{"previous only", &first, nil, &first},
		{"next only", nil, &second, &second},
		{"invalid previous", &negative, &zero, &zero},
		{"invalid next", &first, &negative, &first},
		{"both", &first, &second, &total},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sumCounter(tc.previous, tc.next)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("got %d, want nil", *got)
				}
				return
			}
			if got == nil || *got != *tc.want || got == tc.previous || got == tc.next {
				t.Fatalf("got %v, want a new counter containing %d", got, *tc.want)
			}
		})
	}
}

func TestDesktopMonitorPublishesMeasuredTurnTiming(t *testing.T) {
	client := New(t.TempDir())
	var running atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == languageService+"GetCascadeTrajectory" {
			fmt.Fprint(w, `{"trajectory":{"trajectoryId":"observed","steps":[]}}`)
			return
		}
		if r.URL.Path != conversationService+"ListConversations" {
			http.NotFound(w, r)
			return
		}
		state := "RUN_STATE_IDLE"
		if running.Load() {
			state = "RUN_STATE_RUNNING"
		}
		fmt.Fprintf(w, `{"conversations":[%s]}`, desktopConversation("observed", state, `{}`))
	}))
	defer server.Close()
	writeHub(t, client, "hub_usage_monitor.json", server.URL, os.Getpid(), time.Now())
	path, err := client.transcriptPath("observed")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var events []protocol.TimelineEvent
	var summaries []protocol.SessionSummary
	watcher := monitor{
		client: client, watching: make(map[string]*watchedSession),
		emit:    func(event protocol.TimelineEvent) { events = append(events, event) },
		publish: func(summary protocol.SessionSummary) { summaries = append(summaries, summary) },
	}
	ctx := context.Background()
	watcher.poll(ctx)
	running.Store(true)
	appendTranscript(t, path, []byte(`{"type":"USER_INPUT","step_index":1,"content":"start"}`+"\n"))
	watcher.poll(ctx)
	watcher.watching["observed"].timing.started = time.Now().Add(-2 * time.Second)
	appendTranscript(t, path, []byte(`{"type":"PLANNER_RESPONSE","step_index":2,"model":"fixture","content":"response","input_tokens":40,"cache_read_tokens":60,"output_tokens":12}`+"\n"))
	watcher.poll(ctx)
	update := events[len(events)-1]
	if update.Type != protocol.EventUsageUpdate || update.Usage == nil || update.Usage.TokensPerSecond == nil ||
		*update.Usage.TokensPerSecond <= 0 || update.Usage.DurationMs < 2000 {
		t.Fatalf("missing measured live usage: %+v; usage %+v", update, update.Usage)
	}
	if len(summaries) != 1 || summaries[0].Status != protocol.StatusRunning || summaries[0].Usage.TurnCount != 0 ||
		summaries[0].Usage.Cumulative.CacheHitPercent == nil || *summaries[0].Usage.Cumulative.CacheHitPercent != 60 {
		t.Fatalf("missing active cumulative usage: %+v", summaries)
	}
	running.Store(false)
	watcher.poll(ctx)
	done := events[len(events)-1]
	if done.Type != protocol.EventDone || done.Usage == nil || done.Usage.TokensPerSecond == nil ||
		done.Usage.DurationMs < update.Usage.DurationMs || len(summaries) != 2 || summaries[1].Usage.TurnCount != 1 ||
		summaries[1].Usage.Cumulative.OutputTokens != 12 {
		t.Fatalf("missing completion telemetry: %+v; summaries %+v", done, summaries)
	}
	// A cancelled follow-up that produced no planner telemetry must not reuse
	// the previous turn's usage in its completion event.
	running.Store(true)
	watcher.poll(ctx)
	running.Store(false)
	watcher.poll(ctx)
	if event := events[len(events)-1]; event.Type != protocol.EventDone || event.Usage != nil || len(summaries) != 2 {
		t.Fatalf("reused prior turn telemetry: %+v", event)
	}
}
