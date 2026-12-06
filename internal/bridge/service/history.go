package service

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

type historyTurn struct {
	events []protocol.TimelineEvent
	prompt string
	start  time.Time
}

func splitHistory(events []protocol.TimelineEvent) []historyTurn {
	var turns []historyTurn
	start := 0
	for index, event := range events {
		if event.Type != protocol.EventUserMessage || index == start {
			continue
		}
		turns = append(turns, makeHistoryTurn(events[start:index]))
		start = index
	}
	if start < len(events) {
		turns = append(turns, makeHistoryTurn(events[start:]))
	}
	return turns
}

func makeHistoryTurn(events []protocol.TimelineEvent) historyTurn {
	first := events[0]
	result := historyTurn{events: events, start: first.Timestamp}
	if first.Type != protocol.EventUserMessage {
		return result
	}
	result.prompt = strings.TrimSpace(strings.ReplaceAll(first.Text, "\r\n", "\n"))
	if first.Engine == protocol.EngineDesktop {
		result.prompt = desktopPromptIdentity(result.prompt)
	}
	var data protocol.UserMessageData
	if json.Unmarshal(first.Data, &data) == nil {
		for _, attachment := range data.Attachments {
			result.prompt += "\x00" + attachment.ID
		}
	}
	return result
}

// Desktop records the request alongside native metadata in USER_INPUT.
// Compare the enclosed prompt to ACP's replay without rewriting the event.
func desktopPromptIdentity(prompt string) string {
	const opening, closing = "<USER_REQUEST>", "</USER_REQUEST>"
	if !strings.HasPrefix(prompt, opening) {
		return prompt
	}
	end := strings.LastIndex(prompt, closing)
	if end < len(opening) {
		return prompt
	}
	trailing := strings.TrimSpace(prompt[end+len(closing):])
	if trailing != "" && !strings.HasPrefix(trailing, "<ADDITIONAL_METADATA>") && !strings.HasPrefix(trailing, "<USER_SETTINGS_CHANGE>") {
		return prompt
	}
	return strings.TrimSpace(prompt[len(opening):end])
}

func mergeSessionHistory(native, local []protocol.TimelineEvent, limit int) []protocol.TimelineEvent {
	local = joinPlanReplayPrompt(local)
	if len(native) == 0 {
		return historyTail(local, limit)
	}
	if len(local) == 0 {
		return historyTail(native, limit)
	}
	desktop, acp := splitHistory(native), splitHistory(local)
	// Match in reverse order: repeating a prompt is common, so keep turn
	// ordering and pair each mirrored prompt with at most one native turn.
	lastNative := len(desktop) - 1
	var unmatched []historyTurn
	for index := len(acp) - 1; index >= 0; index-- {
		turn := acp[index]
		match := -1
		for candidate := lastNative; turn.prompt != "" && candidate >= 0; candidate-- {
			other := desktop[candidate]
			if turn.prompt != other.prompt {
				continue
			}
			if turn.start.IsZero() || other.start.IsZero() ||
				(turn.start.Sub(other.start) <= time.Minute && other.start.Sub(turn.start) <= time.Minute) {
				match = candidate
				break
			}
		}
		if match >= 0 {
			desktop[match].events = mergeMirroredTurn(desktop[match].events, turn.events)
			lastNative = match - 1
		} else if !turn.start.IsZero() && (turn.prompt != "" || index != 0 || lastNative == len(desktop)-1) {
			// If the ACP window starts partway through an already matched
			// sequence, its unanchored prefix has no identity of its own. An
			// untimed replay also cannot be placed after native transcript turns.
			unmatched = append(unmatched, turn)
		}
	}
	for index := len(unmatched) - 1; index >= 0; index-- {
		desktop = append(desktop, unmatched[index])
	}
	// A source may lack timestamps on loaded events. Leave those groups in
	// source order rather than sorting them ahead of older known turns.
	allTimed := true
	for _, turn := range desktop {
		allTimed = allTimed && !turn.start.IsZero()
	}
	if allTimed {
		sort.SliceStable(desktop, func(i, j int) bool { return desktop[i].start.Before(desktop[j].start) })
	}
	merged := make([]protocol.TimelineEvent, 0, len(native)+len(local))
	for _, turn := range desktop {
		merged = append(merged, turn.events...)
	}
	return historyTail(merged, limit)
}

// Native ACP replay emits /plan and its following prompt as adjacent chunks.
// Join only that replay shape, leaving timestamped user messages untouched.
func joinPlanReplayPrompt(events []protocol.TimelineEvent) []protocol.TimelineEvent {
	joined := make([]protocol.TimelineEvent, 0, len(events))
	for _, event := range events {
		if last := len(joined) - 1; last >= 0 {
			prefix := joined[last]
			if prefix.Type == protocol.EventUserMessage && event.Type == protocol.EventUserMessage &&
				prefix.Engine == protocol.EngineACP && event.Engine == protocol.EngineACP &&
				prefix.Timestamp.IsZero() && event.Timestamp.IsZero() &&
				prefix.Text == "/plan" && strings.HasPrefix(event.Text, " ") {
				event.Text = prefix.Text + event.Text
				joined[last] = event
				continue
			}
		}
		joined = append(joined, event)
	}
	return joined
}

func mergeMirroredTurn(native, local []protocol.TimelineEvent) []protocol.TimelineEvent {
	var nativeText, localText int
	for _, event := range native {
		if event.Type == protocol.EventTextDelta {
			nativeText += len(event.Text)
		}
	}
	for _, event := range local {
		if event.Type == protocol.EventTextDelta {
			localText += len(event.Text)
		}
	}
	if localText > nativeText {
		return includeMirroredPlans(local, native)
	}
	merged := append([]protocol.TimelineEvent{}, native...)
	for _, event := range local {
		switch event.Type {
		case protocol.EventPermissionRequest, protocol.EventPermissionResponse, protocol.EventDone:
			// ACP records live permissions and final turn metrics that need not
			// appear in the mirrored transcript's text and tool steps.
			merged = append(merged, event)
		}
	}
	return includeMirroredPlans(merged, local)
}

func includeMirroredPlans(events, mirror []protocol.TimelineEvent) []protocol.TimelineEvent {
	inserted := false
	for _, plan := range mirror {
		if plan.Type != protocol.EventPlanUpdate {
			continue
		}
		if !inserted {
			events = slices.Clone(events)
			inserted = true
		}
		position := len(events)
		for i, event := range events {
			if event.Type == protocol.EventUserMessage {
				continue
			}
			if event.Type == protocol.EventDone ||
				(plan.Timestamp.IsZero() && event.Type == protocol.EventPlanUpdate && !event.Timestamp.IsZero()) ||
				(!plan.Timestamp.IsZero() && !event.Timestamp.IsZero() && plan.Timestamp.Before(event.Timestamp)) {
				position = i
				break
			}
		}
		events = slices.Insert(events, position, plan)
	}
	return events
}

func historyTail(events []protocol.TimelineEvent, limit int) []protocol.TimelineEvent {
	if len(events) > limit && limit > 0 {
		return events[len(events)-limit:]
	}
	return events
}
