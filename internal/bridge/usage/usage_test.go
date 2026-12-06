package usage

import (
	"math"
	"testing"
	"time"
)

func int64Pointer(value int64) *int64 { return &value }

func TestMeasureUsesReportedCountsAndTurnTiming(t *testing.T) {
	measurement := Measure(ReportedTokens{
		InputTokens: int64Pointer(100), OutputTokens: int64Pointer(40),
		CachedReadTokens: int64Pointer(300), CachedWriteTokens: int64Pointer(20),
		ThoughtTokens: int64Pointer(5), TotalTokens: int64Pointer(465),
	}, 2*time.Second)
	if measurement.ContextTokens != 420 || measurement.ContextWindow != 0 || measurement.DurationMs != 2000 ||
		measurement.CacheHitPercent == nil || math.Abs(*measurement.CacheHitPercent-300.0/420*100) > 1e-9 ||
		measurement.TokensPerSecond == nil || *measurement.TokensPerSecond != 20 {
		t.Fatalf("unexpected turn measurement: %+v", measurement)
	}
	if measurement.TotalTokens != 465 || measurement.ThoughtTokens != 5 {
		t.Fatalf("reported counters were not preserved: %+v", measurement)
	}
}

func TestMeasurePromptContextAndCacheHits(t *testing.T) {
	tests := []struct {
		name     string
		reported ReportedTokens
		context  int64
		cacheHit float64
	}{
		{"omitted cache writes", ReportedTokens{InputTokens: int64Pointer(80), CachedReadTokens: int64Pointer(20)}, 100, 20},
		{"zero cache reads", ReportedTokens{InputTokens: int64Pointer(100), CachedReadTokens: int64Pointer(0)}, 100, 0},
		{"inclusive input", ReportedTokens{
			InputTokens: int64Pointer(100), CachedReadTokens: int64Pointer(60), CachedWriteTokens: int64Pointer(25),
			OutputTokens: int64Pointer(15), ThoughtTokens: int64Pointer(5), TotalTokens: int64Pointer(120),
		}, 100, 60},
		{"exclusive input with matching total", ReportedTokens{
			InputTokens: int64Pointer(50), CachedReadTokens: int64Pointer(25), CachedWriteTokens: int64Pointer(25),
			OutputTokens: int64Pointer(10), ThoughtTokens: int64Pointer(2), TotalTokens: int64Pointer(112),
		}, 100, 25},
		{"cache-only counters", ReportedTokens{CachedReadTokens: int64Pointer(30), CachedWriteTokens: int64Pointer(10)}, 40, 75},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			measurement := Measure(test.reported, 0)
			if measurement.ContextTokens != test.context || measurement.CacheHitPercent == nil ||
				math.Abs(*measurement.CacheHitPercent-test.cacheHit) > 1e-9 {
				t.Fatalf("got %+v, want context %d and cache hit %g%%", measurement, test.context, test.cacheHit)
			}
		})
	}
}

func TestInputOnlyHasContextWithoutACacheRate(t *testing.T) {
	measurement := Measure(ReportedTokens{InputTokens: int64Pointer(100)}, time.Second)
	if measurement.CacheHitPercent != nil || measurement.TokensPerSecond != nil ||
		measurement.ContextTokens != 100 || measurement.TotalTokens != 0 || measurement.ContextWindow != 0 {
		t.Fatalf("unexpected input-only telemetry: %+v", measurement)
	}
}

func TestAccumulateOnlyAddsTurnCounters(t *testing.T) {
	first := Measure(ReportedTokens{OutputTokens: int64Pointer(12)}, time.Second)
	second := Measure(ReportedTokens{OutputTokens: int64Pointer(8)}, 2*time.Second)
	previous := Accumulate(nil, first)
	current := Accumulate(previous, second)
	if current.TurnCount != 2 || current.Latest != second || current.Cumulative.OutputTokens != 20 ||
		current.Cumulative.DurationMs != 3000 || current.Cumulative.TokensPerSecond != nil ||
		previous.Cumulative.OutputTokens != 12 {
		t.Fatalf("unexpected totals: %+v, previous %+v", current.Cumulative, previous.Cumulative)
	}
}
