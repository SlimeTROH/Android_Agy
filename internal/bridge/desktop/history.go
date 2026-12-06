package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

// History returns the most recent complete events in chronological order.
func (c *Client) History(id string, limit int) ([]protocol.TimelineEvent, error) {
	events, _, _, err := c.HistoryPage(id, limit, nil)
	return events, err
}

// HistoryPage pages backward by chronological event offset.
func (c *Client) HistoryPage(id string, limit int, beforeIndex *int) ([]protocol.TimelineEvent, bool, *int, error) {
	return c.HistoryPageContext(context.Background(), id, limit, beforeIndex)
}

func (c *Client) HistoryPageContext(ctx context.Context, id string, limit int, beforeIndex *int) ([]protocol.TimelineEvent, bool, *int, error) {
	if limit < 0 || limit > 1000 {
		return nil, false, nil, fmt.Errorf("%w: history limit must be between 0 and 1000", ErrInvalidInput)
	}
	if limit == 0 {
		if _, err := c.transcriptPath(id); err != nil {
			return nil, false, nil, err
		}
		return []protocol.TimelineEvent{}, false, nil, nil
	}
	window := desktopHistoryWindow{limit: limit, before: beforeIndex}
	if err := c.readHistory(ctx, id, &window); err != nil {
		return nil, false, nil, err
	}
	events := window.chronological()
	end := window.total
	if beforeIndex != nil {
		end = min(max(0, *beforeIndex), end)
	}
	start := end - len(events)
	if start > 0 {
		return events, true, &start, nil
	}
	return events, false, nil, nil
}

// HistoryEvents supplies the full Desktop side of a mixed Desktop/ACP history.
func (c *Client) HistoryEvents(ctx context.Context, id string) ([]protocol.TimelineEvent, error) {
	window := desktopHistoryWindow{}
	if err := c.readHistory(ctx, id, &window); err != nil {
		return nil, err
	}
	return window.chronological(), nil
}

type desktopHistoryWindow struct {
	limit  int
	before *int
	total  int
	next   int
	events []protocol.TimelineEvent
	tools  []historyToolCall
}

type historyToolCall struct {
	index    int
	id       string
	name     string
	finished bool
}

func (w *desktopHistoryWindow) addStep(kind string, events []protocol.TimelineEvent) {
	switch kind {
	case "PLANNER_RESPONSE", "USER_INPUT", "DONE":
		for _, tool := range w.tools {
			if !tool.finished {
				w.setToolStatus(tool.index, "completed")
			}
		}
		w.tools = w.tools[:0]
	}
	for _, event := range events {
		index := w.total
		if kind == "PLANNER_RESPONSE" && event.Type == protocol.EventToolCall && event.Status == "pending" {
			w.tools = append(w.tools, historyToolCall{index: index, id: event.ToolCallID, name: event.Title})
		}
		if event.Type == protocol.EventToolUpdate {
			w.applyToolResult(event)
		}
		w.total++
		if w.before != nil && index >= *w.before {
			continue
		}
		if w.limit == 0 || len(w.events) < w.limit {
			w.events = append(w.events, event)
			continue
		}
		w.events[w.next] = event
		w.next = (w.next + 1) % w.limit
	}
}

func (w *desktopHistoryWindow) applyToolResult(result protocol.TimelineEvent) {
	for i := range w.tools {
		tool := &w.tools[i]
		if result.ToolCallID != "" {
			if tool.id != result.ToolCallID {
				continue
			}
		} else if tool.finished || (result.Title != "" && tool.name != result.Title) {
			continue
		}
		status := result.Status
		if status == "" {
			status = "completed"
		}
		tool.finished = status != "pending" && status != "in_progress"
		w.setToolStatus(tool.index, status)
		return
	}
}

func (w *desktopHistoryWindow) setToolStatus(index int, status string) {
	// The result may follow the page cursor, but the earlier call can still be retained.
	end := w.total
	if w.before != nil {
		end = min(end, max(0, *w.before))
	}
	start := end - len(w.events)
	if index >= start && index < end {
		w.events[(w.next+index-start)%len(w.events)].Status = status
	}
}

func (w *desktopHistoryWindow) chronological() []protocol.TimelineEvent {
	if len(w.events) == 0 {
		return []protocol.TimelineEvent{}
	}
	if w.next == 0 {
		return w.events
	}
	return append(append(make([]protocol.TimelineEvent, 0, len(w.events)), w.events[w.next:]...), w.events[:w.next]...)
}

func (c *Client) readHistory(ctx context.Context, id string, window *desktopHistoryWindow) error {
	path, err := c.transcriptPath(id)
	if err != nil {
		return err
	}
	var tail transcriptTail
	err = tail.read(path, nil, func(line []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if step, present, err := decodeTranscriptStep(line); present && err == nil {
			window.addStep(step.Type, step.events(id))
		}
		return nil
	})
	if err != nil {
		return err
	}
	// A closed historical file can end in a complete JSON line without a newline.
	if len(tail.partial) > 0 && !tail.discarding {
		if step, present, err := decodeTranscriptStep(tail.partial); present && err == nil {
			window.addStep(step.Type, step.events(id))
		}
	}
	if window.total == 0 {
		request := struct {
			ID string `json:"cascadeId"`
		}{id}
		response := trajectoryHistory{id: id, window: window}
		if err := c.rpc(ctx, languageService, "GetCascadeTrajectory", request, &response, true); err != nil {
			// Older/offline hubs can still expose conversations without a usable
			// transcript or trajectory.
			if !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnavailable) {
				return err
			}
			window.total, window.next, window.events, window.tools = 0, 0, nil, nil
		}
	}
	c.enrichHistoryModels(ctx, window.events)
	return nil
}

func (c *Client) enrichHistoryModels(ctx context.Context, events []protocol.TimelineEvent) {
	var models map[string]modelLimit
	for i := range events {
		event := &events[i]
		if event.Model == "" {
			continue
		}
		if models == nil {
			read, cancel := context.WithTimeout(ctx, 2*time.Second)
			models = c.modelCatalog(read)
			cancel()
			if models == nil {
				return
			}
		}
		info := models[event.Model]
		event.ModelName = info.DisplayName
		if event.Usage != nil {
			event.Usage.ContextWindow = max(0, info.MaxTokens)
		}
	}
}

type trajectoryHistory struct {
	id     string
	window *desktopHistoryWindow
}

func (h *trajectoryHistory) decode(input io.Reader) error {
	h.window.total, h.window.next, h.window.events, h.window.tools = 0, 0, nil, nil
	decoder := json.NewDecoder(input)
	err := decodeInteractionObject(decoder, func(key string) error {
		if key != "trajectory" {
			return skipInteractionValue(decoder)
		}
		return decodeInteractionObject(decoder, func(key string) error {
			if key != "steps" {
				return skipInteractionValue(decoder)
			}
			start, err := decoder.Token()
			if err != nil || start == nil {
				return err
			}
			if start != json.Delim('[') {
				return fmt.Errorf("expected trajectory steps array")
			}
			for index := int64(0); decoder.More(); index++ {
				var step trajectoryHistoryStep
				if err := decoder.Decode(&step); err != nil {
					var mismatch *json.UnmarshalTypeError
					if errors.As(err, &mismatch) {
						continue
					}
					return err
				}
				h.window.addStep(strings.TrimPrefix(step.Type, "CORTEX_STEP_TYPE_"), step.events(h.id, index))
			}
			_, err = decoder.Token()
			return err
		})
	})
	if err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("unexpected data after trajectory")
	}
	return nil
}

type trajectoryHistoryStep struct {
	Type     string `json:"type"`
	Status   string `json:"status"`
	Metadata struct {
		CreatedAt time.Time `json:"createdAt"`
		Source    string    `json:"source"`
		Model     struct {
			ID json.RawMessage `json:"model"`
		} `json:"modelUsage"`
		ToolCall desktopInteractionTool `json:"toolCall"`
	} `json:"metadata"`
	UserInput struct {
		Items []struct {
			Text string `json:"text"`
		} `json:"items"`
	} `json:"userInput"`
	PlannerResponse struct {
		Response         string `json:"response"`
		ModifiedResponse string `json:"modifiedResponse"`
		Thinking         string `json:"thinking"`
	} `json:"plannerResponse"`
}

func (s trajectoryHistoryStep) events(id string, index int64) []protocol.TimelineEvent {
	status := "DONE"
	switch s.Status {
	case "CORTEX_STEP_STATUS_DONE", "CORTEX_STEP_STATUS_CLEARED":
	case "CORTEX_STEP_STATUS_ERROR", "CORTEX_STEP_STATUS_FAILED":
		if s.Metadata.ToolCall.Name == "" {
			return nil
		}
		status = "failed"
	default:
		return nil
	}
	step := transcriptStep{Index: &index, CreatedAt: s.Metadata.CreatedAt, Source: s.Metadata.Source,
		Status: status}
	_ = json.Unmarshal(s.Metadata.Model.ID, &step.Model)
	switch s.Type {
	case "CORTEX_STEP_TYPE_USER_INPUT":
		var text strings.Builder
		for _, item := range s.UserInput.Items {
			text.WriteString(item.Text)
		}
		if text.Len() == 0 {
			return nil
		}
		step.Type, step.Content = "USER_INPUT", protocol.JSON(text.String())
	case "CORTEX_STEP_TYPE_PLANNER_RESPONSE":
		step.Type = "PLANNER_RESPONSE"
		if text := interactionText(s.PlannerResponse.ModifiedResponse, s.PlannerResponse.Response); text != "" {
			step.Content = protocol.JSON(text)
		}
		if s.PlannerResponse.Thinking != "" {
			step.Thinking = protocol.JSON(s.PlannerResponse.Thinking)
		}
	default:
		tool := s.Metadata.ToolCall
		if tool.Name == "" {
			return nil
		}
		step.Type, step.ToolCallID, step.ToolName = "TOOL_CALL", tool.ID, tool.Name
		if json.Valid([]byte(tool.ArgumentsJSON)) {
			step.Content = json.RawMessage(tool.ArgumentsJSON)
		} else if tool.Name == "update_steps" {
			step.Content = tool.Args
		}
	}
	return step.events(id)
}
