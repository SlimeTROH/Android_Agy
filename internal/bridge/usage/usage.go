// Package usage derives telemetry from counters and timing reported by the engines.
package usage

import (
	"math"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

// ReportedTokens distinguishes counters the engine omitted from measured zeroes.
type ReportedTokens struct {
	InputTokens       *int64
	OutputTokens      *int64
	CachedReadTokens  *int64
	CachedWriteTokens *int64
	ThoughtTokens     *int64
	TotalTokens       *int64
}

func Measure(reported ReportedTokens, elapsed time.Duration) *protocol.UsageMetrics {
	input, hasInput := count(reported.InputTokens)
	output, hasOutput := count(reported.OutputTokens)
	read, hasRead := count(reported.CachedReadTokens)
	write, hasWrite := count(reported.CachedWriteTokens)
	thought, hasThought := count(reported.ThoughtTokens)
	total, hasTotal := count(reported.TotalTokens)
	if !hasInput && !hasOutput && !hasRead && !hasWrite && !hasThought && !hasTotal && elapsed <= 0 {
		return nil
	}
	metrics := &protocol.UsageMetrics{
		InputTokens: input, OutputTokens: output, CachedReadTokens: read, CachedWriteTokens: write,
		ThoughtTokens: thought, TotalTokens: total, DurationMs: max(0, elapsed.Milliseconds()),
	}
	promptTokens := input + read + write
	if hasTotal && hasInput && hasRead && total > 0 && read > 0 && read <= input {
		// Some providers already include cache counts in their reported input.
		inclusiveDifference := math.Abs(float64(input + output + thought - total))
		exclusiveDifference := math.Abs(float64(promptTokens + output + thought - total))
		if inclusiveDifference < exclusiveDifference {
			promptTokens = input
		}
	}
	if hasInput || hasRead || hasWrite {
		metrics.ContextTokens = promptTokens
	}
	if hasRead && promptTokens > 0 {
		percent := min(100, max(0, float64(read)/float64(promptTokens)*100))
		metrics.CacheHitPercent = &percent
	}
	if hasOutput && elapsed > 0 {
		rate := float64(output) / elapsed.Seconds()
		metrics.TokensPerSecond = &rate
	}
	return metrics
}

func count(raw *int64) (int64, bool) {
	if raw == nil || *raw < 0 {
		return 0, false
	}
	return *raw, true
}

// Accumulate creates a snapshot after one completed turn. Context and rates are per-turn values.
func Accumulate(previous *protocol.SessionUsage, final *protocol.UsageMetrics) *protocol.SessionUsage {
	if final == nil {
		return previous
	}
	var snapshot protocol.SessionUsage
	var total protocol.UsageMetrics
	if previous != nil {
		snapshot.TurnCount = previous.TurnCount
		if previous.Cumulative != nil {
			total = *previous.Cumulative
		}
	}
	total.InputTokens += final.InputTokens
	total.OutputTokens += final.OutputTokens
	total.CachedReadTokens += final.CachedReadTokens
	total.CachedWriteTokens += final.CachedWriteTokens
	total.ThoughtTokens += final.ThoughtTokens
	total.TotalTokens += final.TotalTokens
	total.DurationMs += final.DurationMs
	snapshot.Latest = final
	snapshot.Cumulative = &total
	snapshot.TurnCount++
	return &snapshot
}
