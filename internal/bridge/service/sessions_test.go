package service

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestUnifiedCatalogPreservesNativeMetadataAndLiveACP(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	native := protocol.SessionSummary{ID: "shared", Engine: protocol.EngineDesktop, Title: "Native title",
		ProjectID: "native-project", ProjectName: "Native workspace", ProjectPath: root, CWD: root,
		Status: protocol.StatusRunning, Archived: true, UpdatedAt: now, CreatedAt: now.Add(-time.Hour),
		Model: "desktop-model", Usage: &protocol.SessionUsage{TurnCount: 2, Latest: &protocol.UsageMetrics{
			InputTokens: 80, ContextTokens: 100, ContextWindow: 1000000}}}
	local := protocol.SessionSummary{ID: native.ID, Engine: protocol.EngineACP, Title: "ACP title",
		CWD: filepath.Join(root, "nested"), Status: protocol.StatusIdle, Model: "acp-model", ModelName: "ACP model",
		AvailableModels: []protocol.ModelInfo{{ID: "acp-model"}}, AvailableEfforts: []string{"high"}, AvailableModes: []string{"plan"},
		Effort: "high", Mode: "plan", ApprovalPolicy: protocol.ApprovalAuto, UpdatedAt: now.Add(time.Second)}
	d := &daemon{}
	rows := d.mergeCatalog(map[string]protocol.SessionSummary{native.ID: native}, []protocol.SessionSummary{local})
	if len(rows) != 1 {
		t.Fatalf("duplicate conversation in catalog: %+v", rows)
	}
	got := rows[0]
	if !got.Archived || got.Status != protocol.StatusRunning || got.ModelName != local.ModelName || got.Model != local.Model ||
		got.ProjectID != native.ProjectID || got.ProjectName != native.ProjectName || got.ProjectPath != root || got.CWD != local.CWD ||
		got.Title != native.Title || got.UpdatedAt != local.UpdatedAt || got.CreatedAt != native.CreatedAt || got.ApprovalPolicy != protocol.ApprovalAuto ||
		got.Mode != local.Mode || got.Effort != local.Effort || len(got.AvailableModes) != 1 || got.Usage != native.Usage {
		t.Fatalf("invalid shared session: %+v", got)
	}
	local.Status = protocol.StatusRunning
	local.Usage = &protocol.SessionUsage{Latest: &protocol.UsageMetrics{OutputTokens: 7}}
	if report := d.mergeSession(native, local).Usage; report.TurnCount != 2 || report.Latest.OutputTokens != 7 ||
		report.Latest.ContextWindow != 1000000 || report.Latest.ContextTokens != 100 {
		t.Fatalf("live ACP telemetry lost Desktop usage or context: %+v, latest %+v", report, report.Latest)
	}
	if local.Usage.Latest.ContextWindow != 0 || local.Usage.Latest.ContextTokens != 0 {
		t.Fatalf("merging modified the original ACP metrics: %+v", local.Usage.Latest)
	}
	local.Usage.Latest.ContextWindow, local.Usage.Latest.ContextTokens = 200000, 200
	if latest := d.mergeSession(native, local).Usage.Latest; latest.ContextWindow != 200000 || latest.ContextTokens != 200 {
		t.Fatalf("reported ACP context was overwritten: %+v", latest)
	}
}

func TestSessionContextWindowUsesDesktopModelLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/product.v1.ConversationService/ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case "/exa.language_server_pb.LanguageServerService/GetAvailableModels":
			_, _ = io.WriteString(w, `{"response":{"models":{"known-model":{"maxTokens":200000}}}}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	home := t.TempDir()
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
	d := &daemon{desktop: desktop.New(home)}
	cached := &protocol.SessionUsage{Latest: &protocol.UsageMetrics{ContextTokens: 500}}
	summary := protocol.SessionSummary{Model: "known-model", Usage: cached}
	d.fillContextWindow(t.Context(), &summary)
	if latest := summary.Usage.Latest; latest.ContextWindow != 200000 || latest.ContextTokens != 500 {
		t.Fatalf("missing model context limit: %+v", latest)
	}
	if cached.Latest.ContextWindow != 0 {
		t.Fatalf("filling the model limit modified cached usage: %+v", cached.Latest)
	}
}

func TestACPTurnSuppressesDesktopUntilIdleDrain(t *testing.T) {
	d := &daemon{}
	if !d.turns.claim("shared") || d.turns.claim("shared") || d.suppressDesktop("unrelated", true) {
		t.Fatal("incorrect ACP ownership")
	}
	if !d.suppressDesktop("shared", false) {
		t.Fatal("ACP turn did not suppress transcript")
	}
	d.turns.finish("shared")
	if !d.suppressDesktop("shared", true) || !d.suppressDesktop("shared", false) || d.suppressDesktop("shared", true) {
		t.Fatal("Desktop cursor was not drained exactly through the first idle poll")
	}
}

func TestHistoryKeepsEarlierTurnsAndDeduplicatesMirroredACP(t *testing.T) {
	now := time.Now().UTC()
	event := func(kind protocol.EventType, text string, offset time.Duration) protocol.TimelineEvent {
		return protocol.TimelineEvent{Type: kind, Text: text, Timestamp: now.Add(offset)}
	}
	native := []protocol.TimelineEvent{
		event(protocol.EventUserMessage, "earlier", -time.Hour),
		event(protocol.EventTextDelta, "history", -time.Hour),
		event(protocol.EventUserMessage, "shared", 0),
		event(protocol.EventTextDelta, "same response", time.Second),
	}
	local := []protocol.TimelineEvent{
		event(protocol.EventUserMessage, "shared", 0),
		event(protocol.EventTextDelta, "same response", time.Second),
		event(protocol.EventDone, "", time.Second),
		event(protocol.EventUserMessage, "new", 2*time.Second),
		event(protocol.EventTextDelta, "streaming", 2*time.Second),
	}
	merged := mergeSessionHistory(native, local, 20)
	if len(merged) != 7 || merged[0].Text != "earlier" || merged[4].Type != protocol.EventDone || merged[5].Text != "new" {
		t.Fatalf("unexpected merged timeline: %+v", merged)
	}
}

func TestHistoryDeduplicatesDesktopRequestEnvelopeAndACPReplay(t *testing.T) {
	const wrapped = "<USER_REQUEST>\nwrite the summary\n</USER_REQUEST>\n<ADDITIONAL_METADATA>source</ADDITIONAL_METADATA>"
	native := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, Text: wrapped},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineDesktop, Text: "summary"},
	}
	local := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: "write the summary"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineACP, Text: "summary"},
	}
	if merged := mergeSessionHistory(native, local, 10); len(merged) != 2 || merged[0].Text != wrapped {
		t.Fatalf("Desktop and ACP copies formed two turns: %+v", merged)
	}
}

func TestHistoryDeduplicatesSplitPlanReplay(t *testing.T) {
	native := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, Text: "<USER_REQUEST>\n/plan draft the summary\n</USER_REQUEST>"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineDesktop, Text: "summary"},
	}
	local := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: "/plan"},
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: " draft the summary"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineACP, Text: "summary"},
	}
	if merged := mergeSessionHistory(native, local, 10); len(merged) != 2 || merged[0].Text != native[0].Text {
		t.Fatalf("Desktop and split ACP plan replay formed two turns: %+v", merged)
	}
}

func TestDisplayedWorkspaceIsNotANewFileAuthorization(t *testing.T) {
	d := &daemon{workspaces: []protocol.WorkspaceInfo{{Path: t.TempDir()}}}
	local := protocol.SessionSummary{ID: "shared", Engine: protocol.EngineACP, CWD: t.TempDir()}
	native := protocol.SessionSummary{ID: local.ID, Engine: protocol.EngineDesktop}
	merged := d.mergeSession(native, local)
	if got := d.workspaceBoundary(merged); got.path != "" {
		t.Fatalf("a mobile-supplied cwd became a trusted Desktop path: %+v", got)
	}
}
