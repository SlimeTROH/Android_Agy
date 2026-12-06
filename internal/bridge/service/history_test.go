package service

import (
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestSessionDetailAdjustsCursorForFrameLimit(t *testing.T) {
	summary := protocol.SessionSummary{ID: "desktop", Title: strings.Repeat("t", protocol.MaxFrameBytes-(64<<10))}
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
	if length := len(protocol.JSON(detail)); length >= protocol.MaxFrameBytes {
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
