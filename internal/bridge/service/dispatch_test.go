package service

import (
	"strings"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestHistoryFitsFrameBudget(t *testing.T) {
	summary := protocol.SessionSummary{ID: "session", Engine: protocol.EngineDesktop}
	largeText := strings.Repeat("x", protocol.MaxFrameBytes*3/4)
	history := []protocol.TimelineEvent{
		{Type: protocol.EventTextDelta, Text: largeText},
		{Type: protocol.EventTextDelta, Text: largeText},
		{Type: protocol.EventDiff, Data: protocol.JSON(strings.Repeat("x", protocol.MaxFrameBytes))},
	}
	result := sessionDetail(summary, history)
	if !result.HistoryTruncated || len(result.History) != 2 {
		t.Fatalf("expected the two newest entries, got %d with truncated=%t", len(result.History), result.HistoryTruncated)
	}
	if result.History[1].Type != protocol.EventError || result.History[1].ErrorCode != protocol.CodePayloadTooLarge {
		t.Fatal("oversized diff did not produce a bounded error event")
	}
	if len(protocol.JSON(result)) >= protocol.MaxFrameBytes {
		t.Fatal("session detail exceeds the WebSocket frame budget")
	}
}
