package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const waitingStep = "CORTEX_STEP_STATUS_WAITING"

type desktopInteractionTool struct {
	ID            string          `json:"id,omitempty"`
	Name          string          `json:"name,omitempty"`
	Title         string          `json:"title,omitempty"`
	Args          json.RawMessage `json:"args,omitempty"`
	ArgumentsJSON string          `json:"argumentsJson,omitempty"`
}

type desktopInteractionResource struct {
	Action string `json:"action,omitempty"`
	Target string `json:"target,omitempty"`
}

type desktopCommand struct {
	CommandLine          string `json:"commandLine"`
	ProposedCommandLine  string `json:"proposedCommandLine"`
	SubmittedCommandLine string `json:"submittedCommandLine"`
}

type desktopQuestionOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type desktopQuestion struct {
	Question      string                  `json:"question"`
	Options       []desktopQuestionOption `json:"options"`
	IsMultiSelect bool                    `json:"isMultiSelect"`
}

type desktopInteractionStep struct {
	Type         string                  `json:"type"`
	Status       string                  `json:"status"`
	TrajectoryID string                  `json:"trajectoryId"`
	StepIndex    *int64                  `json:"stepIndex"`
	ToolCall     *desktopInteractionTool `json:"toolCall"`
	RunCommand   desktopCommand          `json:"runCommand"`
	UserInput    *desktopUserInput       `json:"userInput"`
	Metadata     struct {
		CreatedAt                time.Time               `json:"createdAt"`
		ToolCall                 *desktopInteractionTool `json:"toolCall"`
		SourceTrajectoryStepInfo struct {
			TrajectoryID string `json:"trajectoryId"`
			StepIndex    *int64 `json:"stepIndex"`
		} `json:"sourceTrajectoryStepInfo"`
	} `json:"metadata"`
	RequestedInteraction *struct {
		ActionDescription string `json:"actionDescription"`
		Permission        *struct {
			ActionDescription string                      `json:"actionDescription"`
			Resource          *desktopInteractionResource `json:"resource"`
		} `json:"permission"`
		FilePermission *struct {
			ActionDescription string `json:"actionDescription"`
			AbsolutePathURI   string `json:"absolutePathUri"`
		} `json:"filePermission"`
		RunCommand  *desktopCommand `json:"runCommand"`
		AskQuestion *struct {
			Questions []desktopQuestion `json:"questions"`
		} `json:"askQuestion"`
	} `json:"requestedInteraction"`
	position int64
}

type desktopUserInput struct {
	Query string `json:"query"`
	Items []struct {
		Text string `json:"text"`
	} `json:"items"`
	Media []struct {
		MimeType    string `json:"mimeType"`
		URI         string `json:"uri"`
		DisplayName string `json:"displayName"`
	} `json:"media"`
}

func (s desktopInteractionStep) queuedInput() bool {
	if s.Type != "CORTEX_STEP_TYPE_USER_INPUT" || s.UserInput == nil {
		return false
	}
	switch s.Status {
	case "CORTEX_STEP_STATUS_DONE", "CORTEX_STEP_STATUS_CLEARED",
		"CORTEX_STEP_STATUS_CANCELED", "CORTEX_STEP_STATUS_ERROR",
		"CORTEX_STEP_STATUS_HALTED", "CORTEX_STEP_STATUS_INTERRUPTED", "CORTEX_STEP_STATUS_INVALID":
		return false
	default:
		return true
	}
}

func (s desktopInteractionStep) queuedMessage(id string) protocol.TimelineEvent {
	index := s.StepIndex
	if index == nil {
		index = &s.position
	}
	var text strings.Builder
	for _, item := range s.UserInput.Items {
		text.WriteString(item.Text)
	}
	event := engineprompt.RestoreAttachments(protocol.TimelineEvent{
		Type: protocol.EventUserMessage, Engine: protocol.EngineDesktop, SessionID: id, Status: "queued",
		Timestamp: s.Metadata.CreatedAt, StepIndex: index, Text: interactionText(text.String(), s.UserInput.Query),
	})
	const open, close = "<USER_REQUEST>", "</USER_REQUEST>"
	if start, end := strings.Index(event.Text, open), strings.LastIndex(event.Text, close); start >= 0 && end >= start+len(open) {
		event.Text = event.Text[start+len(open) : end]
	}
	event.Text = strings.TrimSpace(event.Text)
	var media []transcriptMedia
	for _, item := range s.UserInput.Media {
		media = append(media, transcriptMedia{MimeType: item.MimeType, URI: item.URI, DisplayName: item.DisplayName})
	}
	return (transcriptStep{Media: media}).withUserMedia(event)
}

type pendingTrajectory struct {
	id    string
	steps []desktopInteractionStep
}

// Decode one step at a time; only waiting interactions and queued input are retained.
func (p *pendingTrajectory) decode(input io.Reader) error {
	p.id, p.steps = "", nil
	decoder := json.NewDecoder(input)
	err := decodeInteractionObject(decoder, func(key string) error {
		if key != "trajectory" {
			return skipInteractionValue(decoder)
		}
		return decodeInteractionObject(decoder, func(key string) error {
			switch key {
			case "trajectoryId":
				return decoder.Decode(&p.id)
			case "steps":
				start, err := decoder.Token()
				if err != nil || start == nil {
					return err
				}
				if start != json.Delim('[') {
					return fmt.Errorf("expected trajectory steps array")
				}
				for position := int64(0); decoder.More(); position++ {
					step := desktopInteractionStep{position: position}
					if err := decoder.Decode(&step); err != nil {
						return err
					}
					if step.queuedInput() || step.Status == waitingStep && step.RequestedInteraction != nil {
						p.steps = append(p.steps, step)
					}
				}
				_, err = decoder.Token()
				return err
			default:
				return skipInteractionValue(decoder)
			}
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

func decodeInteractionObject(decoder *json.Decoder, field func(string) error) error {
	start, err := decoder.Token()
	if err != nil {
		return err
	}
	if start != json.Delim('{') {
		return fmt.Errorf("expected trajectory object")
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok {
			return fmt.Errorf("expected trajectory field")
		}
		if err := field(name); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}

func skipInteractionValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil || (token != json.Delim('{') && token != json.Delim('[')) {
		return err
	}
	for depth := 1; depth > 0; {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
	return nil
}

type desktopApprovalOption struct {
	ID   string `json:"optionId"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type desktopInteraction struct {
	Kind            string                      `json:"interactionKind"`
	TrajectoryID    string                      `json:"trajectoryId"`
	StepIndex       int64                       `json:"stepIndex"`
	ToolCall        *desktopInteractionTool     `json:"toolCall,omitempty"`
	Resource        *desktopInteractionResource `json:"resource,omitempty"`
	AbsolutePathURI string                      `json:"absolutePathUri,omitempty"`
	CommandLine     string                      `json:"commandLine,omitempty"`
	Questions       []desktopQuestion           `json:"questions,omitempty"`
	Options         []desktopApprovalOption     `json:"options,omitempty"`
	command         desktopCommand
}

func (s desktopInteractionStep) interaction(trajectoryID string) (desktopInteraction, string) {
	source := s.Metadata.SourceTrajectoryStepInfo
	interaction := desktopInteraction{TrajectoryID: interactionText(s.TrajectoryID, source.TrajectoryID, trajectoryID),
		StepIndex: s.position, ToolCall: s.ToolCall}
	if s.StepIndex != nil {
		interaction.StepIndex = *s.StepIndex
	} else if source.StepIndex != nil {
		interaction.StepIndex = *source.StepIndex
	} else if source.TrajectoryID != "" {
		// Protobuf JSON can omit a zero-valued source step index.
		interaction.StepIndex = 0
	}
	if interaction.ToolCall == nil {
		interaction.ToolCall = s.Metadata.ToolCall
	}
	if interaction.ToolCall != nil {
		tool := *interaction.ToolCall
		if len(tool.Args) == 0 && json.Valid([]byte(tool.ArgumentsJSON)) {
			tool.Args = json.RawMessage(tool.ArgumentsJSON)
		}
		tool.ArgumentsJSON = ""
		interaction.ToolCall = &tool
	}
	request := s.RequestedInteraction
	title := request.ActionDescription
	switch {
	case request.Permission != nil:
		interaction.Kind = "permission"
		interaction.Resource = request.Permission.Resource
		interaction.CommandLine = interactionText(s.RunCommand.CommandLine, s.RunCommand.ProposedCommandLine)
		title = interactionText(request.Permission.ActionDescription, title)
	case request.FilePermission != nil:
		interaction.Kind = "file_permission"
		interaction.AbsolutePathURI = request.FilePermission.AbsolutePathURI
		title = interactionText(request.FilePermission.ActionDescription, title)
	case request.RunCommand != nil:
		interaction.Kind = "run_command"
		native := request.RunCommand
		interaction.CommandLine = interactionText(native.CommandLine, native.ProposedCommandLine, s.RunCommand.CommandLine, s.RunCommand.ProposedCommandLine)
		interaction.command.ProposedCommandLine = interactionText(native.ProposedCommandLine, s.RunCommand.ProposedCommandLine, interaction.CommandLine)
		interaction.command.SubmittedCommandLine = interactionText(native.SubmittedCommandLine, s.RunCommand.SubmittedCommandLine, interaction.CommandLine)
	case request.AskQuestion != nil:
		interaction.Kind = "ask_question"
		interaction.Questions = request.AskQuestion.Questions
		if len(interaction.Questions) > 0 {
			title = interactionText(interaction.Questions[0].Question, title)
		}
	default:
		return desktopInteraction{}, ""
	}
	if interaction.Kind != "ask_question" {
		interaction.Options = []desktopApprovalOption{
			{protocol.DecisionAllowOnce, protocol.DecisionAllowOnce, "允许一次"},
			{protocol.DecisionAllowSession, protocol.DecisionAllowSession, "本会话允许"},
			{protocol.DecisionDeny, protocol.DecisionDeny, "拒绝"},
		}
	}
	if interaction.ToolCall != nil {
		title = interactionText(title, interaction.ToolCall.Title, interaction.ToolCall.Name)
	}
	return interaction, interactionText(title, "Antigravity 正在等待回复")
}

func interactionText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

type desktopInteractionState struct {
	mu       sync.Mutex
	pending  map[string]desktopInteraction
	answered map[string]protocol.TimelineEvent
}

func (c *Client) interactionState(id string) *desktopInteractionState {
	state, _ := c.pendingInteractions.LoadOrStore(id, &desktopInteractionState{})
	return state.(*desktopInteractionState)
}

// PendingInteractions refreshes active Desktop prompts, queued input, and interaction RPC metadata.
func (c *Client) PendingInteractions(ctx context.Context, id string) ([]protocol.TimelineEvent, error) {
	if err := validateID(id); err != nil {
		return nil, err
	}
	state := c.interactionState(id)
	state.mu.Lock()
	defer state.mu.Unlock()
	return c.refreshInteractions(ctx, id, state)
}

func (c *Client) refreshInteractions(ctx context.Context, id string, state *desktopInteractionState) ([]protocol.TimelineEvent, error) {
	var trajectory pendingTrajectory
	request := struct {
		ID string `json:"cascadeId"`
	}{id}
	if err := c.rpc(ctx, languageService, "GetCascadeTrajectory", request, &trajectory, true); err != nil {
		return nil, err
	}
	var events []protocol.TimelineEvent
	pending := make(map[string]desktopInteraction)
	for _, step := range trajectory.steps {
		if step.queuedInput() {
			event := step.queuedMessage(id)
			if event.Text != "" || len(event.Data) != 0 {
				events = append(events, event)
			}
		}
		if step.Status != waitingStep || step.RequestedInteraction == nil {
			continue
		}
		interaction, title := step.interaction(trajectory.id)
		if interaction.Kind == "" || interaction.TrajectoryID == "" || interaction.StepIndex < 0 {
			continue
		}
		permissionID := fmt.Sprintf("desktop:%s:%d", interaction.TrajectoryID, interaction.StepIndex)
		if _, answered := state.answered[permissionID]; answered {
			continue
		}
		if _, seen := pending[permissionID]; seen {
			continue
		}
		pending[permissionID] = interaction
		event := protocol.TimelineEvent{
			Type: protocol.EventPermissionRequest, SessionID: id, Engine: protocol.EngineDesktop,
			Timestamp: step.Metadata.CreatedAt, Title: title, PermissionID: permissionID, Data: protocol.JSON(interaction),
		}
		if interaction.ToolCall != nil {
			event.ToolCallID = interaction.ToolCall.ID
		}
		events = append(events, event)
	}
	state.pending = pending
	return events, nil
}

// RespondInteraction resolves a prompt through Desktop using its trajectory identity.
func (c *Client) RespondInteraction(ctx context.Context, id string, input protocol.PermissionRespond) error {
	if err := validateID(id); err != nil {
		return err
	}
	switch input.Decision {
	case protocol.DecisionAllowOnce, protocol.DecisionAllowSession, protocol.DecisionDeny:
	default:
		return fmt.Errorf("%w: invalid permission decision", ErrInvalidInput)
	}
	state := c.interactionState(id)
	state.mu.Lock()
	defer state.mu.Unlock()
	if _, answered := state.answered[input.PermissionID]; answered {
		return nil
	}
	pending, ok := state.pending[input.PermissionID]
	if !ok {
		if _, err := c.refreshInteractions(ctx, id, state); err != nil {
			return err
		}
		pending, ok = state.pending[input.PermissionID]
		if !ok {
			return fmt.Errorf("%w: Desktop interaction is no longer waiting", ErrNotFound)
		}
	}
	response, err := pending.response(input)
	if err != nil {
		return err
	}
	request := struct {
		ID          string         `json:"cascadeId"`
		Interaction map[string]any `json:"interaction"`
	}{id, response}
	if err := c.rpc(ctx, languageService, "HandleCascadeUserInteraction", request, nil, false); err != nil {
		return err
	}
	if state.answered == nil {
		state.answered = make(map[string]protocol.TimelineEvent)
	}
	state.answered[input.PermissionID] = protocol.TimelineEvent{
		Type: protocol.EventPermissionResponse, SessionID: id, Engine: protocol.EngineDesktop,
		PermissionID: input.PermissionID, Decision: input.Decision, Timestamp: time.Now().UTC(),
		Data: protocol.JSON(map[string]string{"reason": input.Reason}),
	}
	delete(state.pending, input.PermissionID)
	return nil
}

func (p desktopInteraction) response(input protocol.PermissionRespond) (map[string]any, error) {
	allow := input.Decision != protocol.DecisionDeny
	scope := "PERMISSION_SCOPE_ONCE"
	if input.Decision == protocol.DecisionAllowSession {
		scope = "PERMISSION_SCOPE_CONVERSATION"
	}
	response := map[string]any{"trajectoryId": p.TrajectoryID, "stepIndex": p.StepIndex}
	switch p.Kind {
	case "permission":
		response["permission"] = map[string]any{"allow": allow, "scope": scope, "userDenyInstruction": input.Reason}
	case "file_permission":
		response["filePermission"] = map[string]any{"allow": allow, "scope": scope, "absolutePathUri": p.AbsolutePathURI}
	case "run_command":
		response["runCommand"] = map[string]any{"confirm": allow,
			"proposedCommandLine": p.command.ProposedCommandLine, "submittedCommandLine": p.command.SubmittedCommandLine}
	case "ask_question":
		answers := []desktopQuestionAnswer{}
		if allow {
			var err error
			answers, err = p.questionAnswers(input.Answers)
			if err != nil {
				return nil, err
			}
		}
		response["askQuestion"] = map[string]any{"responses": answers, "cancelled": !allow}
	default:
		return nil, fmt.Errorf("%w: Desktop interaction %q", ErrUnsupported, p.Kind)
	}
	return response, nil
}

type desktopQuestionAnswer struct {
	desktopQuestion
	SelectedOptionIDs []string `json:"selectedOptionIds,omitempty"`
	WriteInResponse   string   `json:"writeInResponse,omitempty"`
	Skipped           bool     `json:"skipped,omitempty"`
}

func (p desktopInteraction) questionAnswers(input []protocol.AskQuestionAnswer) ([]desktopQuestionAnswer, error) {
	if len(input) != len(p.Questions) {
		return nil, fmt.Errorf("%w: answer or skip each Desktop question", ErrInvalidInput)
	}
	answers := make([]desktopQuestionAnswer, 0, len(input))
	for i, answer := range input {
		question := p.Questions[i]
		if answer.Question != "" && answer.Question != question.Question {
			return nil, fmt.Errorf("%w: answer does not match the waiting Desktop question", ErrInvalidInput)
		}
		if !question.IsMultiSelect && len(answer.SelectedOptionIDs) > 1 {
			return nil, fmt.Errorf("%w: select at most one option for this Desktop question", ErrInvalidInput)
		}
		for _, id := range answer.SelectedOptionIDs {
			if !slices.ContainsFunc(question.Options, func(option desktopQuestionOption) bool { return option.ID == id }) {
				return nil, fmt.Errorf("%w: unknown Desktop question option", ErrInvalidInput)
			}
		}
		answers = append(answers, desktopQuestionAnswer{desktopQuestion: question,
			SelectedOptionIDs: answer.SelectedOptionIDs, WriteInResponse: answer.WriteInResponse, Skipped: answer.Skipped})
	}
	return answers, nil
}

func (c *Client) interactionResolution(id, permissionID string) protocol.TimelineEvent {
	if entry, ok := c.pendingInteractions.Load(id); ok {
		state := entry.(*desktopInteractionState)
		state.mu.Lock()
		answer, ok := state.answered[permissionID]
		state.mu.Unlock()
		if ok {
			return answer
		}
	}
	return protocol.TimelineEvent{
		Type: protocol.EventPermissionResponse, SessionID: id, Engine: protocol.EngineDesktop,
		PermissionID: permissionID, Timestamp: time.Now().UTC(),
	}
}
