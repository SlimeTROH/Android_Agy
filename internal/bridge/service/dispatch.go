package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/internal/bridge/screen"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type codedError struct {
	code string
	err  error
}

func (err codedError) Error() string { return err.err.Error() }

func failure(code, message string) error {
	return codedError{code: code, err: errors.New(message)}
}

func (d *daemon) execute(ctx context.Context, request protocol.Envelope) protocol.Envelope {
	result, err := d.dispatch(ctx, request)
	if err == nil {
		return request.Reply(result)
	}
	code := protocol.CodeInternal
	var explicit codedError
	switch {
	case errors.As(err, &explicit):
		code = explicit.code
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = protocol.CodeTimeout
	case errors.Is(err, acp.ErrNotFound), errors.Is(err, acp.ErrPermissionNotFound), errors.Is(err, desktop.ErrNotFound):
		code = protocol.CodeNotFound
	case errors.Is(err, acp.ErrInvalidInput), errors.Is(err, desktop.ErrInvalidInput):
		code = protocol.CodeBadRequest
	case errors.Is(err, acp.ErrUnavailable), errors.Is(err, desktop.ErrUnavailable):
		code = protocol.CodeUnavailable
	case errors.Is(err, desktop.ErrUnsupported):
		code = protocol.CodeUnsupported
	case errors.Is(err, acp.ErrBusy):
		code = protocol.CodeBusy
	}
	return protocol.Failure(request, code, err.Error())
}

func payload(request protocol.Envelope, output any) error {
	if len(request.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(request.Data, output); err != nil {
		return failure(protocol.CodeBadRequest, fmt.Sprintf("invalid %s payload: %v", request.Method, err))
	}
	return nil
}

func (d *daemon) dispatch(ctx context.Context, request protocol.Envelope) (any, error) {
	switch request.Method {
	case protocol.MethodHostStatus:
		host := d.host
		host.LastSeen = time.Now().UTC()
		return protocol.HostStatus{Host: host, Engines: []protocol.EngineStatus{
			engineStatus(protocol.EngineACP, d.acp.Available()),
			engineStatus(protocol.EngineDesktop, d.desktop.Health(ctx)),
		}}, nil
	case protocol.MethodHostScreenshot:
		var input protocol.HostScreenshotRequest
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		capture := d.captureScreenshot
		if capture == nil {
			capture = screen.Capture
		}
		image, err := capture(input)
		switch {
		case errors.Is(err, screen.ErrScreenLocked):
			return nil, failure(protocol.CodeUnavailable, "PC 当前处于锁屏或熄屏状态，无法截屏")
		case errors.Is(err, screen.ErrUnsupported):
			return nil, failure(protocol.CodeUnsupported, "此主机不支持截屏")
		case errors.Is(err, screen.ErrInvalidDisplay):
			return nil, failure(protocol.CodeBadRequest, "显示器不可用")
		}
		return image, err
	case protocol.MethodSessionsList:
		return d.sessions(ctx), nil
	case protocol.MethodProjectsList:
		return d.projects(ctx), nil
	case protocol.MethodQuotaGet:
		return d.desktop.Quota(ctx)
	case protocol.MethodSessionsCreate:
		return d.create(ctx, request)
	case protocol.MethodModelsList:
		if models := d.desktop.Models(ctx); len(models) > 0 {
			return protocol.ModelList{Models: models}, nil
		}
		catalogCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		models, err := d.acp.Models(catalogCtx)
		return protocol.ModelList{Models: models}, err
	case protocol.MethodWorkspacesList:
		return protocol.WorkspaceList{Workspaces: d.workspaces}, nil
	case protocol.MethodCommandsList:
		return d.commandsList(ctx, request)
	case protocol.MethodFilesList, protocol.MethodFilesDownload:
		return d.filesCommand(ctx, request)
	case protocol.MethodSessionsGet, protocol.MethodSessionsWatch, protocol.MethodSessionsSend, protocol.MethodSessionsCancel,
		protocol.MethodSessionsUpdate, protocol.MethodSessionsDelete, protocol.MethodSessionsSetApproval,
		protocol.MethodPermissionRespond:
		if request.SessionID == "" {
			return nil, failure(protocol.CodeBadRequest, "sessionId is required")
		}
		return d.sessionCommand(ctx, request)
	default:
		return nil, failure(protocol.CodeMethodNotFound, "unknown bridge method")
	}
}

func engineStatus(engine protocol.Engine, err error) protocol.EngineStatus {
	status := protocol.EngineStatus{Engine: engine, Available: err == nil}
	if err != nil {
		status.Detail = err.Error()
	}
	return status
}

func (d *daemon) create(ctx context.Context, request protocol.Envelope) (protocol.SessionSummary, error) {
	var input protocol.SessionCreate
	if err := payload(request, &input); err != nil {
		return protocol.SessionSummary{}, err
	}
	if err := validateAttachmentIDs(input.Attachments); err != nil {
		return protocol.SessionSummary{}, err
	}
	if input.Engine != "" && input.Engine != protocol.EngineACP && input.Engine != protocol.EngineDesktop {
		return protocol.SessionSummary{}, failure(protocol.CodeBadRequest, "unknown engine value")
	}
	if input.ApprovalPolicy != "" && !input.ApprovalPolicy.Valid() {
		return protocol.SessionSummary{}, failure(protocol.CodeBadRequest, "approvalPolicy must be ask or auto")
	}
	if input.Engine != protocol.EngineACP && desktop.SupportsMode(input.Mode) && d.desktop.Health(ctx) == nil {
		projectID, err := d.desktopProjectID(ctx, input)
		if err != nil {
			return protocol.SessionSummary{}, err
		}
		if projectID != "" || input.CWD == "" {
			return d.createDesktop(ctx, input, projectID)
		}
	}
	if err := ctx.Err(); err != nil {
		return protocol.SessionSummary{}, err
	}
	project := d.selectedProject(ctx, input.ProjectID)
	if input.CWD == "" && project.Path != "" {
		input.CWD = project.Path
	}
	if input.CWD == "" {
		input.CWD = d.workspaces[0].Path
	}
	if !filepath.IsAbs(input.CWD) {
		return protocol.SessionSummary{}, failure(protocol.CodeBadRequest, "cwd must be an absolute path on the host")
	}
	if info, err := os.Stat(input.CWD); err != nil || !info.IsDir() {
		return protocol.SessionSummary{}, failure(protocol.CodeBadRequest, "cwd must be an existing directory on the host")
	}
	input.Engine = protocol.EngineACP
	if mode, approval, ok := acpModeOverride(input.Mode); ok {
		input.Mode, input.ApprovalPolicy = mode, approval
	}
	summary, err := d.acp.Create(ctx, input)
	if err != nil {
		return summary, err
	}
	var native protocol.SessionSummary
	if present, err := d.desktop.Get(ctx, summary.ID); err == nil {
		native = present
		d.desktopCatalog.Store(summary.ID, native)
		if input.Title != "" && input.Title != native.Title {
			updated, err := d.desktop.Update(ctx, summary.ID, protocol.SessionUpdate{Title: &input.Title})
			if err != nil {
				// The native session already exists. Avoid returning a failed create
				// that could cause a retry to create a second session.
				fmt.Fprintf(d.errors, "sync Desktop session title: %v\n", err)
			} else {
				native = updated
				d.desktopCatalog.Store(summary.ID, native)
			}
		}
	}
	summary = d.mergeSession(native, summary)
	d.publishSummary(summary)
	if strings.TrimSpace(input.Prompt) != "" || len(input.Attachments) != 0 {
		if err := d.send(ctx, unifiedSession{desktop: native, acp: summary}, input.Prompt, input.Attachments); err != nil {
			summary.InitialPromptError = err.Error()
		} else {
			if current, err := d.acp.Get(summary.ID); err == nil {
				summary = d.mergeSession(native, current)
			}
		}
	}
	return summary, nil
}

func (d *daemon) desktopProjectID(ctx context.Context, input protocol.SessionCreate) (string, error) {
	// Older ACP workspaces use their normalized absolute path as the project ID.
	if id := input.ProjectID; id != "" && !strings.HasPrefix(id, "acp:") && !filepath.IsAbs(id) {
		return id, nil
	}
	if input.CWD != "" {
		projects, err := d.desktop.Projects(ctx)
		if err != nil {
			return "", err
		}
		path := protocol.ACPProjectID(input.CWD)
		for _, project := range projects {
			if protocol.ACPProjectID(project.Path) == path {
				return project.ID, nil
			}
		}
	}
	return "", nil
}

func splitDesktopModel(id string) (family, effort string) {
	if i := strings.LastIndexByte(id, '-'); i >= 0 {
		switch suffix := strings.ToLower(id[i+1:]); suffix {
		case "low", "medium", "high", "xhigh", "max":
			return id[:i], suffix
		}
	}
	return id, ""
}

func (d *daemon) resolveDesktopModel(ctx context.Context, modelID, effort string) (protocol.ModelInfo, string) {
	selected := protocol.ModelInfo{ID: modelID, Engine: protocol.EngineDesktop}
	if modelID == "" {
		return selected, ""
	}
	family, currentEffort := splitDesktopModel(modelID)
	requested := modelID
	if effort != "" {
		requested = family + "-" + strings.ToLower(effort)
	}
	for _, model := range d.desktop.Models(ctx) {
		if model.ID == requested {
			_, selectedEffort := splitDesktopModel(model.ID)
			return model, selectedEffort
		}
		if model.ID == modelID {
			selected = model
		}
	}
	return selected, currentEffort
}

func (d *daemon) createDesktop(ctx context.Context, input protocol.SessionCreate, projectID string) (protocol.SessionSummary, error) {
	model, effort := d.resolveDesktopModel(ctx, input.Model, input.Effort)
	native, err := d.desktop.Create(ctx, protocol.SessionCreate{
		Title: input.Title, Model: model.ID, ProjectID: projectID, EnvironmentID: input.EnvironmentID,
	})
	if err != nil {
		return native, err
	}
	mode := input.Mode
	if mode == "" && input.ApprovalPolicy == protocol.ApprovalAuto {
		mode = "turbo"
	}
	if mode != "" {
		if err := d.desktop.SetPermissionPreset(ctx, native.ID, mode); err != nil {
			// The Desktop conversation already exists. Do not send a turn with
			// a different preset or make a failed create encourage duplicates.
			native.InitialPromptError = fmt.Sprintf("set Desktop execution mode: %v", err)
		} else {
			native.Mode = mode
		}
	}
	if model.ID != "" {
		d.desktopModels.Store(native.ID, desktopModelOverride{model: model, effort: effort})
	}
	native = d.mergeSession(native, protocol.SessionSummary{})
	d.desktopCatalog.Store(native.ID, native)
	d.publishSummary(native)
	if native.InitialPromptError == "" && (strings.TrimSpace(input.Prompt) != "" || len(input.Attachments) != 0) {
		if err := d.send(ctx, unifiedSession{desktop: native}, input.Prompt, input.Attachments); err != nil {
			native.InitialPromptError = err.Error()
		}
	}
	return native, nil
}

func (d *daemon) sessionCommand(ctx context.Context, request protocol.Envelope) (any, error) {
	id := request.SessionID
	if request.Method == protocol.MethodPermissionRespond {
		var input protocol.PermissionRespond
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		if input.PermissionID == "" {
			return nil, failure(protocol.CodeBadRequest, "permissionId is required")
		}
		if strings.HasPrefix(input.PermissionID, "desktop:") {
			return struct{}{}, d.desktop.RespondInteraction(ctx, id, input)
		}
		return struct{}{}, d.acp.Respond(id, input.PermissionID, input.Decision)
	}
	if request.Method == protocol.MethodSessionsGet || request.Method == protocol.MethodSessionsWatch {
		var input protocol.SessionGet
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		if input.HistoryLimit < 0 || input.HistoryLimit > 512 {
			return nil, failure(protocol.CodeBadRequest, "historyLimit must be between 0 and 512")
		}
		if input.HistoryLimit == 0 {
			input.HistoryLimit = 100
		}
		current, err := d.lookupSessionWithDiscovery(ctx, id, input.BeforeIndex == nil)
		if err != nil {
			return nil, err
		}
		desktopRunning := current.desktop.Status == protocol.StatusRunning && !d.acp.IsRunning(id)
		return d.getSession(ctx, current, input.HistoryLimit, desktopRunning, input.BeforeIndex)
	}
	current, err := d.lookupSession(ctx, id)
	if err != nil {
		return nil, err
	}
	acpRunning := d.acp.IsRunning(id)
	desktopRunning := current.desktop.Status == protocol.StatusRunning && !acpRunning
	switch request.Method {
	case protocol.MethodSessionsSend:
		var input protocol.SessionSend
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		if strings.TrimSpace(input.Text) == "" && len(input.Attachments) == 0 {
			return nil, failure(protocol.CodeBadRequest, "text or attachments are required")
		}
		if err := validateAttachmentIDs(input.Attachments); err != nil {
			return nil, err
		}
		return struct{}{}, d.send(ctx, current, input.Text, input.Attachments)
	case protocol.MethodSessionsCancel:
		if acpRunning || current.desktop.ID == "" {
			return struct{}{}, d.acp.Cancel(ctx, id)
		}
		return struct{}{}, d.desktop.Cancel(ctx, id)
	case protocol.MethodSessionsUpdate:
		var input protocol.SessionUpdate
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		return d.update(ctx, current, input, desktopRunning)
	case protocol.MethodSessionsDelete:
		return struct{}{}, d.deleteSession(ctx, current, id, desktopRunning || acpRunning)
	case protocol.MethodSessionsSetApproval:
		var input protocol.ApprovalPolicySet
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		if !input.ApprovalPolicy.Valid() {
			return nil, failure(protocol.CodeBadRequest, "approvalPolicy must be ask or auto")
		}
		return d.update(ctx, current, protocol.SessionUpdate{ApprovalPolicy: &input.ApprovalPolicy}, desktopRunning)
	default:
		return nil, failure(protocol.CodeMethodNotFound, "unknown session method")
	}
}

func sessionDetail(summary protocol.SessionSummary, history []protocol.TimelineEvent, hasEarlier bool, baseIndex int) protocol.SessionDetail {
	return sessionDetailWithPending(summary, history, hasEarlier, baseIndex, nil)
}

func sessionDetailWithPending(summary protocol.SessionSummary, history []protocol.TimelineEvent, hasEarlier bool, baseIndex int, pending []protocol.TimelineEvent) protocol.SessionDetail {
	const overhead = 4096
	remaining := protocol.MaxEncryptedPlaintextBytes - len(protocol.JSON(summary)) - overhead
	if remaining < overhead {
		summary = protocol.SessionSummary{ID: summary.ID, Engine: summary.Engine, Status: summary.Status,
			CreatedAt: summary.CreatedAt, UpdatedAt: summary.UpdatedAt}
		remaining = protocol.MaxEncryptedPlaintextBytes - len(protocol.JSON(summary)) - overhead
	}
	var prompts []protocol.TimelineEvent
	permissions := make([]protocol.TimelineEvent, 0)
	hasSnapshot := pending != nil
	reserve := 0
	if len(history) > 0 {
		reserve = overhead
	}
	for _, event := range pending {
		isPermission := event.Type == protocol.EventPermissionRequest
		event, encoded := boundedTimeline(event)
		if cost := len(encoded) + 1; cost <= remaining-reserve {
			if isPermission && event.Type == protocol.EventPermissionRequest {
				permissions = append(permissions, event)
			} else {
				prompts = append(prompts, event)
				hasSnapshot = hasSnapshot && !isPermission
			}
			remaining -= cost
		} else if isPermission {
			hasSnapshot = false
		}
	}
	start := len(history)
	page := make([]protocol.TimelineEvent, 0, len(history)+len(prompts))
	for start > 0 {
		event, encoded := boundedTimeline(history[start-1])
		cost := len(encoded) + 1
		if cost > remaining {
			if len(page) > 0 {
				break
			}
			event = protocol.TimelineEvent{
				Type: protocol.EventError, SessionID: summary.ID, Engine: summary.Engine,
				Timestamp: event.Timestamp, StepIndex: event.StepIndex, ErrorCode: protocol.CodePayloadTooLarge,
				Text: "timeline event exceeds the WebSocket history frame limit",
			}
			cost = len(protocol.JSON(event)) + 1
		}
		page = append(page, event)
		remaining -= cost
		start--
	}
	slices.Reverse(page)
	result := protocol.SessionDetail{Session: summary, History: append(page, prompts...)}
	if hasSnapshot {
		result.PendingPermissions = &permissions
		// Keep live approvals in history for older Android clients when the
		// compatibility copy fits alongside the authoritative snapshot.
		for _, event := range permissions {
			cost := len(protocol.JSON(event)) + 1
			if cost <= remaining {
				result.History = append(result.History, event)
				remaining -= cost
			}
		}
	} else {
		result.History = append(result.History, permissions...)
	}
	if hasEarlier || start > 0 {
		next := baseIndex + start
		result.HistoryTruncated, result.HasMoreHistory, result.NextBeforeIndex = true, true, &next
	}
	return result
}

func (d *daemon) emit(event protocol.TimelineEvent) {
	var acpStatus protocol.SessionSummary
	if event.Engine == protocol.EngineACP && event.Type == protocol.EventStatusChange && event.Status != protocol.StatusDeleted {
		acpStatus, _ = d.acp.Get(event.SessionID)
		if !acpStatus.UpdatedAt.IsZero() {
			event.Timestamp = acpStatus.UpdatedAt
		}
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}
	if event.Engine == protocol.EngineACP && event.Type == protocol.EventDone {
		d.turns.finish(event.SessionID)
	}
	event, encoded := boundedTimeline(event)
	d.pending.push(protocol.Envelope{
		Version: protocol.Version, Type: protocol.TypeEvent, Method: protocol.MethodTimelineEvent,
		HostID: d.host.ID, SessionID: event.SessionID, Data: encoded,
	})
	if event.Type == protocol.EventStatusChange && event.Status != protocol.StatusDeleted {
		if event.Engine == protocol.EngineACP {
			if acpStatus.ID != "" {
				d.publishSummary(d.mergeSession(d.cachedDesktop(event.SessionID), acpStatus))
			}
		} else {
			d.publishDesktopSummary(protocol.SessionSummary{
				ID: event.SessionID, Engine: protocol.EngineDesktop, Status: event.Status, UpdatedAt: event.Timestamp,
			})
		}
	}
	if event.Type == protocol.EventDone && event.Usage != nil && event.Engine == protocol.EngineACP {
		if summary, err := d.acp.Get(event.SessionID); err == nil {
			d.publishSummary(d.mergeSession(d.cachedDesktop(event.SessionID), summary))
		}
	}
}

func (d *daemon) emitDesktop(event protocol.TimelineEvent) {
	if !d.desktopSuppressed(event.SessionID) {
		d.emit(event)
	}
}

func (d *daemon) publishDesktopSummary(update protocol.SessionSummary) {
	if d.desktopSuppressed(update.ID) {
		return
	}
	native := d.cachedDesktop(update.ID)
	native.ID, native.Engine = update.ID, protocol.EngineDesktop
	native.Status = update.Status
	if update.UpdatedAt.After(native.UpdatedAt) {
		native.UpdatedAt = update.UpdatedAt
	}
	if update.Mode != "" {
		// Annotation snapshots include the observed mode and title, unlike
		// partial run-state and usage updates from the transcript watcher.
		native.Mode, native.Title, native.Archived = update.Mode, update.Title, update.Archived
		native.ApprovalPolicy = desktop.ApprovalForMode(native.Mode)
		if !update.CreatedAt.IsZero() {
			native.CreatedAt = update.CreatedAt
		}
		if update.ProjectID != native.ProjectID || update.ProjectPath != "" {
			native.ProjectID, native.ProjectName, native.ProjectPath = update.ProjectID, update.ProjectName, update.ProjectPath
			native.CWD = update.CWD
		}
	}
	if update.Model != "" {
		native.Model, native.ModelName = update.Model, update.ModelName
	}
	if update.Usage != nil {
		native.Usage = update.Usage
	}
	d.desktopCatalog.Store(native.ID, native)
	if native.CreatedAt.IsZero() && native.Mode == "" {
		// A monitor-only row is partial. Let the mobile merge retain the title,
		// project, and archived fields it already has for this session.
		d.publishSummary(update)
		return
	}
	local, _ := d.acp.Get(native.ID)
	d.publishSummary(d.mergeSession(native, local))
}

func boundedTimeline(event protocol.TimelineEvent) (protocol.TimelineEvent, json.RawMessage) {
	encoded := protocol.JSON(event)
	if len(encoded) < protocol.MaxEncryptedPlaintextBytes-4096 {
		return event, encoded
	}
	event = protocol.TimelineEvent{
		Type: protocol.EventError, SessionID: event.SessionID, Engine: event.Engine,
		Timestamp: event.Timestamp, StepIndex: event.StepIndex, ToolCallID: event.ToolCallID,
		PermissionID: event.PermissionID, ErrorCode: protocol.CodePayloadTooLarge,
		Text: "timeline event exceeds the WebSocket frame limit",
	}
	return event, protocol.JSON(event)
}

func (d *daemon) publishSummary(summary protocol.SessionSummary) {
	d.pending.push(protocol.Envelope{
		Version: protocol.Version, Type: protocol.TypeEvent, Method: protocol.MethodSessionStatus,
		HostID: d.host.ID, SessionID: summary.ID, Data: protocol.JSON(summary),
	})
}
