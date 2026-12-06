package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestNativeSessionCWD(t *testing.T) {
	windowsURI := "/D:/work/conversation%20%E4%B8%80%20%25%20sample"
	want := windowsURI
	if runtime.GOOS == "windows" {
		want = `D:\work\conversation 一 % sample`
	}
	for _, tc := range []struct{ raw, want string }{
		{windowsURI, want}, {`D:\work\literal%20`, `D:\work\literal%20`},
		{`\\server\share\work`, `\\server\share\work`}, {"/home/project", "/home/project"},
	} {
		if got := nativeSessionCWD(tc.raw); got != tc.want {
			t.Errorf("nativeSessionCWD(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestDiscoverAndResumeSharedConversation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []string{"native", "unsupported"} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			var events []protocol.TimelineEvent
			m, err := New(Config{
				Command: executable, AppDataDir: "androidagy-test", StatePath: filepath.Join(dir, "state.json"),
				Env:  []string{"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_RESUME=" + fixture, "ANDROIDAGY_TEST_ACP_CWD=" + dir},
				Emit: func(event protocol.TimelineEvent) { events = append(events, event) },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			sessions, err := m.DiscoverSessions(ctx)
			if err != nil || len(sessions) != 1 || sessions[0].Title != "Existing conversation" {
				t.Fatalf("list sessions: %+v, %v", sessions, err)
			}
			id := sessions[0].ID
			cwds, err := m.DiscoverCWDs(ctx)
			if err != nil || cwds[id] != dir || m.IsLoaded(id) {
				t.Fatalf("discovered CWDs %v, %v, loaded=%t", cwds, err, m.IsLoaded(id))
			}
			resumed, err := m.EnsureLoaded(ctx, id, cwds[id], sessions[0])
			if err != nil || !m.IsLoaded(id) || resumed.Model != "mock-model-high" || len(resumed.AvailableModes) != 2 ||
				resumed.ApprovalPolicy != protocol.ApprovalAsk || len(events) != 0 {
				t.Fatalf("resume: %+v, %v; events %+v", resumed, err, events)
			}
			if history := m.CachedHistory(id, 10); fixture == "unsupported" && (len(history) != 1 || history[0].Text != "restored") {
				t.Fatalf("fallback replay was not available as history: %+v", history)
			}
			title, archived, mode := "Renamed", true, "plan"
			updated, err := m.Update(ctx, id, protocol.SessionUpdate{Title: &title, Archived: &archived, Mode: &mode})
			if err != nil || updated.Title != title || updated.Archived != archived || updated.Mode != mode {
				t.Fatalf("update: %+v, %v", updated, err)
			}
			beforeReplay := len(events)
			for attempt := 0; attempt < 2; attempt++ {
				history, err := m.History(ctx, id, 10)
				if err != nil || len(history) == 0 || history[0].Text != "restored" || !history[0].Timestamp.IsZero() || len(events) != beforeReplay {
					t.Fatalf("passive replay attempt %d: history %+v events %+v err %v", attempt, history, events, err)
				}
			}
			replayed, err := m.Get(id)
			if err != nil || replayed.Mode != mode || replayed.Title != title {
				t.Fatalf("replay changed controls: %+v, %v", replayed, err)
			}
			if err := m.Delete(ctx, id); err != nil || m.IsLoaded(id) {
				t.Fatalf("close resumed conversation: %v", err)
			}
		})
	}
}

func TestMissingSharedConversation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m, err := New(Config{Command: executable, AppDataDir: "androidagy-test", Env: []string{
		"ANDROIDAGY_TEST_MOCK_ACP=1", "ANDROIDAGY_TEST_ACP_RESUME=native", "ANDROIDAGY_TEST_ACP_CWD=" + dir,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := m.EnsureLoaded(ctx, "missing-shared-session", dir, protocol.SessionSummary{}); !errors.Is(err, ErrNotFound) || len(m.List()) != 0 {
		t.Fatalf("missing session: %v, registry: %+v", err, m.List())
	}
}
