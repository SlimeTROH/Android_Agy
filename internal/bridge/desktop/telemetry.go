package desktop

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/usage"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type transcriptTokens struct {
	InputTokens       *int64 `json:"input_tokens"`
	OutputTokens      *int64 `json:"output_tokens"`
	CachedReadTokens  *int64 `json:"cache_read_tokens"`
	CachedWriteTokens *int64 `json:"cache_write_tokens"`
	ThoughtTokens     *int64 `json:"thought_tokens"`
	TotalTokens       *int64 `json:"total_tokens"`
}

func (t transcriptTokens) reported() usage.ReportedTokens {
	return usage.ReportedTokens{
		InputTokens: t.InputTokens, OutputTokens: t.OutputTokens,
		CachedReadTokens: t.CachedReadTokens, CachedWriteTokens: t.CachedWriteTokens,
		ThoughtTokens: t.ThoughtTokens, TotalTokens: t.TotalTokens,
	}
}

// Desktop emits token counts per planner call. Checkpoint rows already aggregate
// earlier calls, so summing those as well would count the same usage twice.
type transcriptUsage struct {
	turnIndex     *int64
	turn          usage.ReportedTokens
	turnPrompt    int64
	prompt        *protocol.UsageMetrics
	promptModel   string
	finished      *protocol.SessionUsage
	finishedModel string
	model         string
	timing        turnObservation
}

func (u *transcriptUsage) add(step transcriptStep) {
	switch step.Type {
	case "USER_INPUT":
		if completed := u.current(false); completed != nil {
			u.finished = usage.AccumulateWithPromptTokens(u.finished, completed, u.turnPrompt)
			u.finishedModel = u.promptModel
		}
		u.turnIndex, u.turn, u.prompt = step.Index, usage.ReportedTokens{}, nil
		u.turnPrompt = 0
		u.promptModel = ""
		u.timing = turnObservation{}
	case "PLANNER_RESPONSE":
		if step.Model != "" {
			u.model = step.Model
		}
		reported := step.reported()
		metrics := usage.Measure(reported, 0)
		if metrics == nil {
			return
		}
		u.turnPrompt += metrics.ContextTokens
		if u.prompt == nil {
			u.turn = reported
		} else {
			u.turn.InputTokens = sumCounter(u.turn.InputTokens, reported.InputTokens)
			u.turn.OutputTokens = sumCounter(u.turn.OutputTokens, reported.OutputTokens)
			u.turn.CachedReadTokens = sumCounter(u.turn.CachedReadTokens, reported.CachedReadTokens)
			u.turn.CachedWriteTokens = sumCounter(u.turn.CachedWriteTokens, reported.CachedWriteTokens)
			u.turn.ThoughtTokens = sumCounter(u.turn.ThoughtTokens, reported.ThoughtTokens)
			u.turn.TotalTokens = sumCounter(u.turn.TotalTokens, reported.TotalTokens)
		}
		u.prompt = metrics
		u.promptModel = step.Model
	}
}

func sumCounter(previous, next *int64) *int64 {
	hasPrevious := previous != nil && *previous >= 0
	hasNext := next != nil && *next >= 0
	if !hasPrevious && !hasNext {
		return nil
	}
	var sum int64
	if hasPrevious {
		sum = *previous
	}
	if hasNext {
		sum += *next
	}
	return &sum
}

type turnObservation struct {
	index   *int64
	started time.Time
	ended   time.Time
}

func (u *transcriptUsage) current(active bool) *protocol.UsageMetrics {
	if u.prompt == nil {
		return nil
	}
	var elapsed time.Duration
	if u.turnIndex != nil && u.timing.index != nil && *u.turnIndex == *u.timing.index && !u.timing.started.IsZero() {
		if !u.timing.ended.IsZero() {
			elapsed = u.timing.ended.Sub(u.timing.started)
		} else if active {
			if observed := time.Since(u.timing.started); observed >= 500*time.Millisecond {
				elapsed = observed
			}
		}
	}
	metrics := usage.Measure(u.turn, elapsed)
	if metrics != nil {
		// The latest planner call describes the current prompt and cache usage.
		metrics.ContextTokens = u.prompt.ContextTokens
		if u.prompt.CacheHitPercent != nil {
			metrics.CacheHitPercent = u.prompt.CacheHitPercent
		}
	}
	return metrics
}

type telemetryRecord struct {
	mu    sync.Mutex
	tail  transcriptTail
	usage transcriptUsage
}

type telemetryCache struct {
	sessions sync.Map
	modelsMu sync.Mutex
	models   map[string]modelLimit
	checked  time.Time
}

type modelLimit struct {
	MaxTokens   int64           `json:"maxTokens"`
	DisplayName string          `json:"displayName"`
	Model       json.RawMessage `json:"model"`
}

func (c *Client) withUsage(ctx context.Context, summary protocol.SessionSummary) protocol.SessionSummary {
	model, name, snapshot, _ := c.readUsage(ctx, summary.ID, summary.Status == protocol.StatusRunning, nil)
	if model != "" {
		summary.Model = model
		summary.ModelName = name
	}
	summary.Usage = snapshot
	return summary
}

func (c *Client) readUsage(ctx context.Context, id string, active bool, observation *turnObservation) (string, string, *protocol.SessionUsage, *protocol.UsageMetrics) {
	path, err := c.transcriptPath(id)
	if err != nil {
		return "", "", nil, nil
	}
	entry, _ := c.telemetry.sessions.LoadOrStore(id, &telemetryRecord{})
	record := entry.(*telemetryRecord)
	record.mu.Lock()
	_ = record.tail.read(path, func() { record.usage = transcriptUsage{} }, func(line []byte) error {
		step, present, err := decodeTranscriptStep(line)
		if err == nil && present {
			record.usage.add(step)
		}
		return nil
	})
	if observation != nil && observation.index != nil {
		record.usage.timing = *observation
	}
	current := record.usage.current(active)
	previous := record.usage.finished
	promptTokens := record.usage.turnPrompt
	model, promptModel, finishedModel := record.usage.model, record.usage.promptModel, record.usage.finishedModel
	record.mu.Unlock()
	info := c.describeModel(ctx, model)

	var snapshot *protocol.SessionUsage
	if current != nil {
		if promptModel == "" {
			promptModel = model
		}
		current.ContextWindow = c.ModelWindow(ctx, promptModel)
		snapshot = usage.AccumulateWithPromptTokens(previous, current, promptTokens)
		if active {
			// Preview the current usage without counting the turn as finished.
			snapshot.TurnCount--
		}
	} else if previous != nil {
		copy := *previous
		if previous.Latest != nil {
			if finishedModel == "" {
				finishedModel = model
			}
			latest := *previous.Latest
			latest.ContextWindow = c.ModelWindow(ctx, finishedModel)
			copy.Latest = &latest
		}
		snapshot = &copy
	}
	return model, info.DisplayName, snapshot, current
}

// ModelWindow returns the Desktop model's reported context limit, or zero if unavailable.
func (c *Client) ModelWindow(ctx context.Context, model string) int64 {
	return max(0, c.describeModel(ctx, model).MaxTokens)
}

func (c *Client) describeModel(ctx context.Context, model string) modelLimit {
	if model == "" {
		return modelLimit{}
	}
	return c.modelCatalog(ctx)[model]
}

// Models lists the IDs and display names reported by Antigravity Desktop.
func (c *Client) Models(ctx context.Context) []protocol.ModelInfo {
	catalog := c.modelCatalog(ctx)
	models := make([]protocol.ModelInfo, 0, len(catalog))
	for id, model := range catalog {
		if id == "" {
			continue
		}
		name := model.DisplayName
		if name == "" {
			name = id
		}
		models = append(models, protocol.ModelInfo{ID: id, Name: name, Engine: protocol.EngineDesktop})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models
}

func (c *Client) modelCatalog(ctx context.Context) map[string]modelLimit {
	if ctx.Err() != nil {
		return nil
	}
	cache := &c.telemetry
	cache.modelsMu.Lock()
	defer cache.modelsMu.Unlock()
	if time.Since(cache.checked) >= time.Minute {
		var result struct {
			Response struct {
				Models map[string]modelLimit `json:"models"`
			} `json:"response"`
		}
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.rpc(read, languageService, "GetAvailableModels", struct{}{}, &result, true)
		cancel()
		if err == nil {
			cache.models = result.Response.Models
		}
		cache.checked = time.Now()
	}
	return cache.models
}

// Quota returns the installed Desktop account's reported quota buckets.
func (c *Client) Quota(ctx context.Context) (protocol.QuotaSummary, error) {
	var result struct {
		Response protocol.QuotaSummary `json:"response"`
	}
	if err := c.rpc(ctx, languageService, "RetrieveUserQuotaSummary", struct{}{}, &result, true); err != nil {
		return protocol.QuotaSummary{}, err
	}
	if result.Response.Groups == nil {
		result.Response.Groups = []protocol.QuotaGroup{}
	}
	return result.Response, nil
}
