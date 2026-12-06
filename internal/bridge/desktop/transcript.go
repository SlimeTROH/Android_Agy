package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/androidagy/androidagy/internal/attachment"
	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
	"github.com/androidagy/androidagy/internal/bridge/usage"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const maxStepBytes = 8 << 20

type transcriptStep struct {
	Index     *int64    `json:"step_index"`
	Source    string    `json:"source"`
	Type      string    `json:"type"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	Model     string    `json:"model"`
	transcriptTokens
	Content    json.RawMessage `json:"content"`
	Thinking   json.RawMessage `json:"thinking"`
	Error      json.RawMessage `json:"error"`
	ToolCallID string          `json:"tool_call_id"`
	ToolName   string          `json:"tool_name"`
	ToolCalls  []struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool_calls"`
	Media []struct {
		MimeType string `json:"mime_type"`
		URI      string `json:"uri"`
	} `json:"media"`
	Diff json.RawMessage `json:"diff"`
}

func decodeTranscriptStep(line []byte) (transcriptStep, bool, error) {
	var step transcriptStep
	line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte{0xef, 0xbb, 0xbf}))
	if len(line) == 0 {
		return step, false, nil
	}
	if err := json.Unmarshal(line, &step); err != nil {
		return step, false, fmt.Errorf("decode Desktop transcript step: %w", err)
	}
	if step.Type == "" {
		return step, false, errors.New("Desktop transcript step has no type")
	}
	return step, true, nil
}

func transcriptEvents(id string, line []byte) ([]protocol.TimelineEvent, error) {
	step, present, err := decodeTranscriptStep(line)
	if !present || err != nil {
		return nil, err
	}
	return step.events(id), nil
}

func (step transcriptStep) events(id string) []protocol.TimelineEvent {
	base := protocol.TimelineEvent{
		SessionID: id, Engine: protocol.EngineDesktop, Timestamp: step.CreatedAt,
		StepIndex: step.Index, Source: step.Source, Model: step.Model,
		InputTokens: step.InputTokens, OutputTokens: step.OutputTokens,
	}
	var events []protocol.TimelineEvent
	makeTextEvent := func(eventType protocol.EventType, value json.RawMessage) protocol.TimelineEvent {
		event := base
		event.Type = eventType
		if len(value) > 0 && !bytes.Equal(value, []byte("null")) {
			if json.Unmarshal(value, &event.Text) != nil {
				event.Data = value
			}
		}
		return event
	}
	if len(step.Thinking) > 0 && !bytes.Equal(step.Thinking, []byte("null")) {
		events = append(events, makeTextEvent(protocol.EventThoughtDelta, step.Thinking))
	}
	switch step.Type {
	case "USER_INPUT":
		event := engineprompt.RestoreAttachments(makeTextEvent(protocol.EventUserMessage, step.Content))
		events = append(events, step.withUserMedia(event))
	case "PLANNER_RESPONSE":
		if len(step.Content) > 0 && !bytes.Equal(step.Content, []byte("null")) {
			events = append(events, makeTextEvent(protocol.EventTextDelta, step.Content))
		}
	case "TOOL_CALL":
		call := makeTextEvent(protocol.EventToolCall, step.Content)
		call.ToolCallID, call.Title = step.ToolCallID, step.ToolName
		call.Status = normalizeToolStatus(step.Status)
		events = append(events, call)
	case "GENERIC", "TOOL_RESULT", "TOOL_UPDATE":
		update := makeTextEvent(protocol.EventToolUpdate, step.Content)
		update.ToolCallID, update.Title = step.ToolCallID, step.ToolName
		update.Status = normalizeToolStatus(step.Status)
		events = append(events, update)
	case "DIFF":
		if len(step.Diff) == 0 {
			events = append(events, makeTextEvent(protocol.EventDiff, step.Content))
		}
	}
	for index, tool := range step.ToolCalls {
		call := base
		call.Type, call.Title, call.Status = protocol.EventToolCall, tool.Name, "pending"
		call.ToolCallID = tool.ID
		if call.ToolCallID == "" && step.Index != nil {
			call.ToolCallID = fmt.Sprintf("%d.%d", *step.Index, index)
		}
		call.Data = tool.Args
		events = append(events, call)
		if tool.Name == "edit_file" {
			if diff, ok := editDiff(call, tool.Args); ok {
				events = append(events, diff)
			}
		}
	}
	if len(step.Diff) > 0 && !bytes.Equal(step.Diff, []byte("null")) {
		events = append(events, makeTextEvent(protocol.EventDiff, step.Diff))
	}
	if step.Type == "ERROR_MESSAGE" || step.Status == "ERROR" || (len(step.Error) > 0 && !bytes.Equal(step.Error, []byte("null"))) {
		errorText := step.Error
		if len(errorText) == 0 || bytes.Equal(errorText, []byte("null")) {
			errorText = step.Content
		}
		event := makeTextEvent(protocol.EventError, errorText)
		event.ErrorCode = protocol.CodeInternal
		events = append(events, event)
	}
	if step.Type == "PLANNER_RESPONSE" {
		if metrics := usage.Measure(step.reported(), 0); metrics != nil {
			index := -1
			for i := range events {
				if events[i].Type == protocol.EventTextDelta || events[i].Type == protocol.EventThoughtDelta {
					index = i
				}
			}
			if index < 0 {
				event := base
				event.Type, event.Usage = protocol.EventUsageUpdate, metrics
				events = append(events, event)
			} else {
				events[index].Usage = metrics
			}
		}
	}
	if step.Index != nil && len(events) > 1 {
		// One planner step can issue several tool calls. Keep its index on one
		// event of each type so clients won't mistake the other calls for replays.
		indexedTypes := make(map[protocol.EventType]bool)
		for i := range events {
			if indexedTypes[events[i].Type] {
				events[i].StepIndex = nil
			}
			indexedTypes[events[i].Type] = true
		}
	}
	return events
}

func (step transcriptStep) withUserMedia(event protocol.TimelineEvent) protocol.TimelineEvent {
	if len(step.Media) == 0 {
		return event
	}
	var data protocol.UserMessageData
	_ = json.Unmarshal(event.Data, &data)
	legacy := len(data.Attachments)
	for _, media := range step.Media {
		if media.MimeType == "" || media.URI == "" {
			continue
		}
		kind := protocol.AttachmentFile
		name := "attachment"
		if strings.HasPrefix(strings.ToLower(media.MimeType), "image/") {
			kind, name = protocol.AttachmentImage, "image"
		}
		// A URI is presentation metadata, never a Bridge file or download source.
		if parsed, err := url.Parse(media.URI); err == nil && parsed.Path != "" && !strings.EqualFold(parsed.Scheme, "data") {
			name = attachment.Filename(parsed.Path)
		}
		if slices.ContainsFunc(data.Attachments[:legacy], func(ref protocol.AttachmentRef) bool {
			return ref.MimeType == media.MimeType && ref.Name == name
		}) {
			continue
		}
		data.Attachments = append(data.Attachments, protocol.AttachmentRef{
			ID:   fmt.Sprintf("desktop-media-%x", sha256.Sum256([]byte(media.URI))),
			Name: name, MimeType: media.MimeType, Kind: kind,
		})
	}
	if len(data.Attachments) > legacy {
		event.Data = protocol.JSON(data)
	}
	return event
}

func editDiff(call protocol.TimelineEvent, args json.RawMessage) (protocol.TimelineEvent, bool) {
	var edit struct {
		Path        string  `json:"Path"`
		Target      *string `json:"Target"`
		Replacement *string `json:"Replacement"`
	}
	if json.Unmarshal(args, &edit) != nil || edit.Path == "" || edit.Target == nil || edit.Replacement == nil {
		return protocol.TimelineEvent{}, false
	}
	call.Type = protocol.EventDiff
	call.Data = protocol.JSON(map[string]string{"path": edit.Path, "oldText": *edit.Target, "newText": *edit.Replacement})
	return call, true
}

func normalizeToolStatus(status string) string {
	switch status {
	case "RUNNING":
		return "in_progress"
	case "DONE":
		return "completed"
	case "ERROR":
		return "failed"
	default:
		return strings.ToLower(status)
	}
}

func (c *Client) transcriptPath(id string) (string, error) {
	if err := validateID(id); err != nil {
		return "", err
	}
	if c.root == "" {
		return "", fmt.Errorf("%w: user home is unavailable", ErrUnavailable)
	}
	return filepath.Join(c.root, "brain", id, ".system_generated", "logs", "transcript.jsonl"), nil
}

// History returns the most recent complete events in chronological order.
func (c *Client) History(id string, limit int) ([]protocol.TimelineEvent, error) {
	path, err := c.transcriptPath(id)
	if err != nil {
		return nil, err
	}
	if limit < 0 || limit > 1000 {
		return nil, fmt.Errorf("%w: history limit must be between 0 and 1000", ErrInvalidInput)
	}
	if limit == 0 {
		return []protocol.TimelineEvent{}, nil
	}
	ring := make([]protocol.TimelineEvent, limit)
	var used, next int
	var tail transcriptTail
	c.telemetry.modelsMu.Lock()
	models := c.telemetry.models
	c.telemetry.modelsMu.Unlock()
	loadModels := len(models) == 0
	err = tail.read(path, nil, func(line []byte) error {
		events, err := transcriptEvents(id, line)
		if err != nil {
			return err
		}
		for _, event := range events {
			if loadModels && event.Model != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				c.describeModel(ctx, event.Model)
				cancel()
				c.telemetry.modelsMu.Lock()
				models = c.telemetry.models
				c.telemetry.modelsMu.Unlock()
				loadModels = false
			}
			info := models[event.Model]
			event.ModelName = info.DisplayName
			if event.Usage != nil {
				event.Usage.ContextWindow = max(0, info.MaxTokens)
			}
			ring[next] = event
			next = (next + 1) % limit
			used = min(used+1, limit)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if used < limit {
		return ring[:used], nil
	}
	history := make([]protocol.TimelineEvent, 0, used)
	history = append(history, ring[next:]...)
	history = append(history, ring[:next]...)
	return history, nil
}

type transcriptTail struct {
	info       os.FileInfo
	offset     int64
	partial    []byte
	discarding bool
	skipping   bool
}

// skipExisting moves past writes already delivered by the ACP stream, including
// the remainder of an ACP-written line that was incomplete at the handoff.
func (tail *transcriptTail) skipExisting(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		*tail = transcriptTail{}
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	next := transcriptTail{info: info, offset: info.Size()}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := file.ReadAt(last[:], info.Size()-1); err != nil {
			return err
		}
		next.skipping = last[0] != '\n'
	}
	*tail = next
	return nil
}

// seekExisting skips completed history while retaining the beginning of a line
// that Desktop is still writing.
func (tail *transcriptTail) seekExisting(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	const chunkSize = 32 << 10
	data := make([]byte, chunkSize)
	end := info.Size()
	for end > 0 {
		start := max(int64(0), end-chunkSize)
		chunk := data[:end-start]
		if _, err := file.ReadAt(chunk, start); err != nil {
			return err
		}
		if index := bytes.LastIndexByte(chunk, '\n'); index >= 0 {
			tail.info, tail.offset = info, start+int64(index)+1
			return nil
		}
		if info.Size()-start >= maxStepBytes {
			tail.info, tail.offset, tail.discarding = info, info.Size(), true
			return nil
		}
		end = start
	}
	tail.info = info
	return nil
}

func (tail *transcriptTail) read(path string, reset func(), consume func([]byte) error) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		if tail.info != nil && reset != nil {
			reset()
		}
		*tail = transcriptTail{}
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if tail.info != nil && (!os.SameFile(tail.info, info) || info.Size() < tail.offset) {
		if reset != nil {
			reset()
		}
		*tail = transcriptTail{}
	}
	tail.info = info
	if tail.offset == info.Size() {
		return nil
	}
	if _, err := file.Seek(tail.offset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(io.LimitReader(file, info.Size()-tail.offset), 32<<10)
	for {
		data, err := reader.ReadSlice('\n')
		tail.offset += int64(len(data))
		if tail.skipping {
			switch err {
			case nil:
				tail.skipping = false
			case bufio.ErrBufferFull:
			case io.EOF:
				return nil
			default:
				return err
			}
			continue
		}
		if len(tail.partial)+len(data) > maxStepBytes {
			tail.partial = nil
			tail.discarding = true
		}
		if !tail.discarding {
			tail.partial = append(tail.partial, data...)
		}
		switch err {
		case nil:
			line := tail.partial
			tooLong := tail.discarding
			tail.partial, tail.discarding = nil, false
			if tooLong {
				return errors.New("Desktop transcript step exceeds 8 MiB")
			}
			if err := consume(line); err != nil {
				return err
			}
		case io.EOF:
			return nil
		case bufio.ErrBufferFull:
		default:
			return err
		}
	}
}
