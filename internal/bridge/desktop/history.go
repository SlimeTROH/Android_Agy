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
}

func (w *desktopHistoryWindow) add(events []protocol.TimelineEvent) {
	for _, event := range events {
		index := w.total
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
		if events, err := transcriptEvents(id, line); err == nil {
			window.add(events)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// A closed historical file can end in a complete JSON line without a newline.
	if len(tail.partial) > 0 && !tail.discarding {
		if events, err := transcriptEvents(id, tail.partial); err == nil {
			window.add(events)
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
			window.total, window.next, window.events = 0, 0, nil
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
	h.window.total, h.window.next, h.window.events = 0, 0, nil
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
				h.window.add(step.events(h.id, index))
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
	if s.Status != "CORTEX_STEP_STATUS_DONE" && s.Status != "CORTEX_STEP_STATUS_CLEARED" {
		return nil
	}
	step := transcriptStep{Index: &index, CreatedAt: s.Metadata.CreatedAt, Source: s.Metadata.Source,
		Status: "DONE"}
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
