package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestDesktopApprovalSnapshotSeparatesHistoricalRequestsAndExplicitEmpty(t *testing.T) {
	summary := protocol.SessionSummary{ID: "desktop", Engine: protocol.EngineDesktop, Status: protocol.StatusRunning}
	old := protocol.TimelineEvent{Type: protocol.EventPermissionRequest, PermissionID: "old", SessionID: summary.ID}
	live := protocol.TimelineEvent{Type: protocol.EventPermissionRequest, PermissionID: "live", SessionID: summary.ID}
	detail := sessionDetailWithPending(summary, []protocol.TimelineEvent{old}, false, 0, []protocol.TimelineEvent{live})
	if len(detail.History) != 2 || detail.History[0].PermissionID != "old" || detail.History[1].PermissionID != "live" ||
		detail.PendingPermissions == nil ||
		len(*detail.PendingPermissions) != 1 || (*detail.PendingPermissions)[0].PermissionID != "live" {
		t.Fatalf("historical messages polluted the approval snapshot: %+v", detail)
	}
	empty := sessionDetailWithPending(summary, []protocol.TimelineEvent{old}, false, 0, []protocol.TimelineEvent{})
	var wire map[string]json.RawMessage
	_ = json.Unmarshal(protocol.JSON(empty), &wire)
	if string(wire["pendingPermissions"]) != "[]" {
		t.Fatalf("an authoritative empty snapshot was omitted: %s", protocol.JSON(empty))
	}
}

func TestSessionDetailAdjustsCursorForFrameLimit(t *testing.T) {
	summary := protocol.SessionSummary{ID: "desktop", Title: strings.Repeat("t", protocol.MaxEncryptedPlaintextBytes-(64<<10))}
	history := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Text: strings.Repeat("y", 80<<10)},
		{Type: protocol.EventTextDelta, Text: strings.Repeat("x", 80<<10)},
	}
	detail := sessionDetail(summary, history, true, 10)
	if len(detail.History) != 1 || detail.History[0].ErrorCode != protocol.CodePayloadTooLarge ||
		!detail.HasMoreHistory || !detail.HistoryTruncated || detail.NextBeforeIndex == nil || *detail.NextBeforeIndex != 11 {
		t.Fatalf("frame-limited page history count=%d, more=%t, truncated=%t, cursor=%v",
			len(detail.History), detail.HasMoreHistory, detail.HistoryTruncated, detail.NextBeforeIndex)
	}
	if length := len(protocol.JSON(detail)); length >= protocol.MaxEncryptedPlaintextBytes {
		t.Fatalf("encoded page still exceeds frame limit: %d", length)
	}
}

func TestHistoryKeepsNewestDesktopTurnWhenACPReplayIsUntimed(t *testing.T) {
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	desktop := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, Timestamp: now.Add(-time.Hour), Text: "older prompt"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineDesktop, Timestamp: now.Add(-time.Hour), Text: "older answer"},
		{Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, Timestamp: now, Text: "newest prompt"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineDesktop, Timestamp: now, Text: "newest answer"},
	}
	local := []protocol.TimelineEvent{
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Text: "replayed prompt"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineACP, Text: "replayed answer"},
		{Type: protocol.EventUserMessage, Engine: protocol.EngineACP, Timestamp: now.Add(-time.Minute), Text: "earlier live prompt"},
		{Type: protocol.EventTextDelta, Engine: protocol.EngineACP, Timestamp: now.Add(-time.Minute), Text: "earlier live answer"},
	}
	if got := mergeSessionHistory(desktop, local, 2); len(got) != 2 || got[0].Text != "newest prompt" || got[1].Text != "newest answer" {
		t.Fatalf("latest Desktop turn was displaced: %+v", got)
	}
	if got := mergeSessionHistory(nil, local, 10); len(got) != len(local) || got[0].Text != "replayed prompt" {
		t.Fatalf("ACP-only history lost the replay: %+v", got)
	}
}

func TestMirroredHistoryKeepsChecklistsFromEitherEngine(t *testing.T) {
	now := time.Now().UTC()
	for _, richEngine := range []protocol.Engine{protocol.EngineDesktop, protocol.EngineACP} {
		rich := []protocol.TimelineEvent{
			{Type: protocol.EventUserMessage, Engine: richEngine, Text: "check", Timestamp: now},
			{Type: protocol.EventTextDelta, Engine: richEngine, Text: "full answer", Timestamp: now.Add(2 * time.Second)},
		}
		other := protocol.EngineDesktop
		if richEngine == protocol.EngineDesktop {
			other = protocol.EngineACP
		}
		mirror := []protocol.TimelineEvent{
			{Type: protocol.EventUserMessage, Engine: other, Text: "check", Timestamp: now},
			{Type: protocol.EventPlanUpdate, Engine: other, Timestamp: now.Add(time.Second)},
		}
		native, local := rich, mirror
		if richEngine == protocol.EngineACP {
			native, local = mirror, rich
		}
		got := mergeSessionHistory(native, local, 0)
		if len(got) != 3 || got[1].Type != protocol.EventPlanUpdate || got[2].Text != "full answer" {
			t.Fatalf("history with richer %s text lost checklist order: %+v", richEngine, got)
		}
	}
}
