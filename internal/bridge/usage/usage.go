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
	promptTokens := promptTokenCount(metrics)
	if hasInput || hasRead || hasWrite {
		metrics.ContextTokens = promptTokens
	}
	if hasRead && promptTokens > 0 {
		metrics.CacheHitPercent = cacheHitPercent(read, float64(promptTokens))
	}
	if hasOutput && elapsed > 0 {
		rate := float64(output) / elapsed.Seconds()
		metrics.TokensPerSecond = &rate
	}
	return metrics
}

func promptTokenCount(metrics *protocol.UsageMetrics) int64 {
	input, read := metrics.InputTokens, metrics.CachedReadTokens
	prompt := input + read + metrics.CachedWriteTokens
	if metrics.TotalTokens > 0 && read > 0 && read <= input {
		// Some providers already include cache counts in their reported input.
		nonPrompt := metrics.OutputTokens + metrics.ThoughtTokens
		inclusiveDifference := math.Abs(float64(input + nonPrompt - metrics.TotalTokens))
		exclusiveDifference := math.Abs(float64(prompt + nonPrompt - metrics.TotalTokens))
		if inclusiveDifference < exclusiveDifference {
			return input
		}
	}
	return prompt
}

func cacheHitPercent(read int64, prompt float64) *float64 {
	percent := min(100, max(0, float64(read)/prompt*100))
	return &percent
}

func count(raw *int64) (int64, bool) {
	if raw == nil || *raw < 0 {
		return 0, false
	}
	return *raw, true
}

// Accumulate creates a snapshot after one completed turn.
func Accumulate(previous *protocol.SessionUsage, final *protocol.UsageMetrics) *protocol.SessionUsage {
	if final == nil {
		return previous
	}
	return AccumulateWithPromptTokens(previous, final, promptTokenCount(final))
}

// AccumulateWithPromptTokens uses the sum of measured prompts when one turn
// contains multiple model calls and the latest context describes only one call.
func AccumulateWithPromptTokens(previous *protocol.SessionUsage, final *protocol.UsageMetrics, promptTokens int64) *protocol.SessionUsage {
	var snapshot protocol.SessionUsage
	var total protocol.UsageMetrics
	cumulativePrompt := float64(promptTokens)
	if previous != nil {
		snapshot.TurnCount = previous.TurnCount
		if previous.Cumulative != nil {
			total = *previous.Cumulative
			if total.CacheHitPercent != nil && *total.CacheHitPercent > 0 && total.CachedReadTokens > 0 {
				// Recover the prior prompt count from its rate so turns with
				// different input conventions don't skew each other's totals.
				cumulativePrompt += math.Round(float64(total.CachedReadTokens) * 100 / *total.CacheHitPercent)
			} else {
				cumulativePrompt += float64(promptTokenCount(&total))
			}
		}
	}
	total.InputTokens += final.InputTokens
	total.OutputTokens += final.OutputTokens
	total.CachedReadTokens += final.CachedReadTokens
	total.CachedWriteTokens += final.CachedWriteTokens
	total.ThoughtTokens += final.ThoughtTokens
	total.TotalTokens += final.TotalTokens
	total.DurationMs += final.DurationMs
	total.ContextTokens = 0
	cacheReported := total.CachedReadTokens > 0 || final.CacheHitPercent != nil || total.CacheHitPercent != nil
	total.CacheHitPercent = nil
	if cumulativePrompt > 0 && cacheReported {
		total.CacheHitPercent = cacheHitPercent(total.CachedReadTokens, cumulativePrompt)
	}
	snapshot.Latest = final
	snapshot.Cumulative = &total
	snapshot.TurnCount++
	return &snapshot
}
