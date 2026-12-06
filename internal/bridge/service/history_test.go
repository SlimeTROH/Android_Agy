package service

import (
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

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
