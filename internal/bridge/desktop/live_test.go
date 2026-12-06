package desktop

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestDesktopHubLive reads the existing Desktop profile without modifying it.
func TestDesktopHubLive(t *testing.T) {
	if os.Getenv("AGY_LIVE_DESKTOP") != "1" {
		t.Skip("set AGY_LIVE_DESKTOP=1 to probe the local Antigravity Desktop hub")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := New("")
	h, err := client.hubFor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := client.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) == 0 {
		t.Fatal("Desktop ListConversations returned no existing conversations")
	}
	first, err := client.Get(ctx, sessions[0].ID)
	if err != nil || first.ID != sessions[0].ID {
		t.Fatalf("live GetConversation failed: %v", err)
	}
	t.Logf("Desktop LS %s on loopback port %d: ListConversations HTTP 200 (%d conversations); GetConversation HTTP 200", h.Version, h.HTTPPort, len(sessions))
	projects, err := client.Projects(ctx)
	if err != nil || len(projects) == 0 {
		t.Fatalf("live Desktop project discovery failed: %v", err)
	}
	var namedWorkspaces int
	for _, session := range sessions {
		if session.ProjectName != "" && session.CWD != "" {
			namedWorkspaces++
		}
	}
	if namedWorkspaces == 0 {
		t.Fatal("Desktop returned no conversations with resolved workspace metadata")
	}
	t.Logf("ListProjects/ReadProjects resolved %d Desktop projects and %d conversations with names and workspace paths", len(projects), namedWorkspaces)
	var historyCount int
	for _, session := range sessions {
		history, err := client.History(session.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		historyCount += len(history)
	}
	if historyCount == 0 {
		t.Fatal("Desktop conversations had no complete transcript events")
	}
	t.Logf("read %d recent normalized transcript events", historyCount)
	var measured, knownWindows int
	for _, session := range sessions {
		if session.Usage != nil && session.Usage.Latest != nil && session.Usage.Cumulative != nil {
			latest := session.Usage.Latest
			if latest.CacheHitPercent != nil && session.Usage.Cumulative.OutputTokens > 0 {
				measured++
			}
			if latest.ContextWindow > 0 {
				knownWindows++
			}
		}
	}
	if measured == 0 || knownWindows == 0 {
		t.Fatalf("no measured Desktop usage or advertised context windows: usage=%d windows=%d", measured, knownWindows)
	}
	t.Logf("Desktop transcripts supplied cache and token usage for %d conversations; GetAvailableModels supplied %d context windows", measured, knownWindows)
	quota, err := client.Quota(ctx)
	if err != nil || len(quota.Groups) == 0 {
		t.Fatalf("live Desktop quota discovery failed: %v", err)
	}
	var buckets int
	for _, group := range quota.Groups {
		buckets += len(group.Buckets)
	}
	if buckets == 0 {
		t.Fatal("RetrieveUserQuotaSummary returned no quota buckets")
	}
	t.Logf("RetrieveUserQuotaSummary resolved %d quota groups and %d buckets", len(quota.Groups), buckets)
	for _, route := range []string{
		conversationService + "CreateConversation", conversationService + "UpdateConversation", conversationService + "DeleteConversation",
		languageService + "SendUserCascadeMessage", languageService + "CancelCascadeInvocation",
	} {
		request, err := http.NewRequestWithContext(ctx, http.MethodOptions, "http://127.0.0.1:"+strconv.Itoa(h.HTTPPort)+route, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Connect-Protocol-Version", "1")
		request.Header.Set("x-antigravity-csrf-token", h.CSRFToken)
		response, err := client.http.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s OPTIONS returned HTTP %d, want 405", route, response.StatusCode)
		}
		t.Logf("registered route %s answered OPTIONS HTTP %d", route, response.StatusCode)
	}
}
