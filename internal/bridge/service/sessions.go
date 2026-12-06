package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type unifiedSession struct {
	desktop    protocol.SessionSummary
	acp        protocol.SessionSummary
	desktopErr error
}

func (s unifiedSession) useNativeDesktop(acpRunning bool) bool {
	return s.desktop.ID != "" && s.desktopErr == nil && !acpRunning
}

func (d *daemon) lookupSession(ctx context.Context, id string) (unifiedSession, error) {
	return d.lookupSessionWithDiscovery(ctx, id, true)
}

func (d *daemon) lookupSessionWithDiscovery(ctx context.Context, id string, discoverACP bool) (unifiedSession, error) {
	var current unifiedSession
	var acpErr error
	current.acp, acpErr = d.acp.Get(id)
	if acpErr != nil && !errors.Is(acpErr, acp.ErrNotFound) {
		return current, acpErr
	}
	current.desktop, current.desktopErr = d.desktop.Get(ctx, id)
	if current.desktopErr == nil {
		d.desktopCatalog.Store(id, current.desktop)
	} else if errors.Is(current.desktopErr, desktop.ErrNotFound) {
		d.desktopCatalog.Delete(id)
	} else {
		// Continue to identify a previously observed Desktop conversation if its
		// hub is temporarily unavailable, without making a Desktop mutation.
		current.desktop = d.cachedDesktop(id)
	}
	if current.desktop.ID != "" || current.acp.ID != "" {
		return current, nil
	}
	if errors.Is(current.desktopErr, desktop.ErrInvalidInput) {
		return current, current.desktopErr
	}
	if !discoverACP || d.desktop.Health(ctx) == nil {
		return current, current.desktopErr
	}
	discovered, err := d.acp.DiscoverSessions(ctx)
	if err == nil {
		for _, summary := range discovered {
			if summary.ID == id {
				current.acp = summary
				return current, nil
			}
		}
	}
	return current, current.desktopErr
}

func (d *daemon) cachedDesktop(id string) protocol.SessionSummary {
	if row, ok := d.desktopCatalog.Load(id); ok {
		return row.(protocol.SessionSummary)
	}
	return protocol.SessionSummary{}
}

type desktopModelOverride struct {
	model  protocol.ModelInfo
	effort string
}

func (d *daemon) desktopModel(id string) desktopModelOverride {
	if selected, ok := d.desktopModels.Load(id); ok {
		return selected.(desktopModelOverride)
	}
	return desktopModelOverride{}
}

func (d *daemon) mergeSession(desktopRow, acpRow protocol.SessionSummary) protocol.SessionSummary {
	if desktopRow.ID == "" {
		return projectSummary(acpRow, d.workspaces)
	}
	if desktopRow.ProjectPath == "" {
		desktopRow.ProjectPath = desktopRow.CWD
	}
	if acpRow.ID == "" || !d.acp.IsRunning(desktopRow.ID) {
		desktopRow.Engine = protocol.EngineDesktop
		if desktopRow.Mode == "" {
			desktopRow.Mode = "default"
		}
		desktopRow.AvailableModes = desktop.AvailableModes()
		desktopRow.ApprovalPolicy = desktop.ApprovalForMode(desktopRow.Mode)
		if selected := d.desktopModel(desktopRow.ID); selected.model.ID != "" {
			desktopRow.Model = selected.model.ID
			desktopRow.ModelName = selected.model.Name
			desktopRow.Effort = selected.effort
		}
		return desktopRow
	}
	if acpRow.CWD != "" {
		desktopRow.CWD = acpRow.CWD
	}
	if desktopRow.Title == "" {
		desktopRow.Title = acpRow.Title
	}
	if desktopRow.ProjectID == "" {
		// An outside-project Desktop session should not advertise a synthetic
		// workspace ID as a native project ID. Preserve its actual working
		// directory separately so it can still be resumed and sent prompts.
		if acpRow.ProjectID != protocol.ACPProjectID(acpRow.CWD) {
			desktopRow.ProjectID, desktopRow.ProjectName = acpRow.ProjectID, acpRow.ProjectName
		}
	}
	if acpRow.Model != "" {
		desktopRow.Model, desktopRow.ModelName = acpRow.Model, acpRow.ModelName
	}
	desktopRow.AvailableModels, desktopRow.AvailableEfforts, desktopRow.AvailableModes = acpRow.AvailableModels, acpRow.AvailableEfforts, acpRow.AvailableModes
	desktopRow.Effort, desktopRow.Mode, desktopRow.ApprovalPolicy = acpRow.Effort, acpRow.Mode, acpRow.ApprovalPolicy
	if desktopRow.ApprovalPolicy == "" {
		desktopRow.ApprovalPolicy = protocol.ApprovalAsk
	}
	if acpRow.Status == protocol.StatusRunning || (desktopRow.Status != protocol.StatusRunning && acpRow.UpdatedAt.After(desktopRow.UpdatedAt)) {
		desktopRow.Status = acpRow.Status
	}
	if desktopRow.CreatedAt.IsZero() {
		desktopRow.CreatedAt = acpRow.CreatedAt
	}
	if desktopRow.Usage == nil {
		desktopRow.Usage = acpRow.Usage
	} else if acpRow.Usage != nil && (acpRow.Status == protocol.StatusRunning || !acpRow.UpdatedAt.Before(desktopRow.UpdatedAt)) {
		// The Desktop transcript may already mirror ACP turns. Do not sum their
		// cumulative totals; choose one measured total and the latest ACP sample.
		usage := *desktopRow.Usage
		if acpRow.Usage.TurnCount > usage.TurnCount {
			usage = *acpRow.Usage
		}
		if acpRow.Usage.Latest != nil {
			usage.Latest = acpRow.Usage.Latest
			if desktopLatest := desktopRow.Usage.Latest; desktopLatest != nil {
				latest := *usage.Latest
				if latest.ContextWindow == 0 {
					latest.ContextWindow = desktopLatest.ContextWindow
				}
				if latest.ContextTokens == 0 {
					latest.ContextTokens = desktopLatest.ContextTokens
				}
				usage.Latest = &latest
			}
		}
		desktopRow.Usage = &usage
	}
	if acpRow.UpdatedAt.After(desktopRow.UpdatedAt) {
		desktopRow.UpdatedAt = acpRow.UpdatedAt
	}
	return desktopRow
}

func (d *daemon) sessions(ctx context.Context) protocol.SessionsList {
	desktopRows, desktopErr := d.desktop.ListAll(ctx)
	acpRows := d.acp.List()
	if desktopErr == nil {
		for _, row := range desktopRows {
			d.desktopCatalog.Store(row.ID, row)
		}
	} else if discovered, err := d.acp.DiscoverSessions(ctx); err == nil {
		acpRows = append(discovered, acpRows...)
	}
	nativeByID := make(map[string]protocol.SessionSummary, len(desktopRows))
	for _, row := range desktopRows {
		nativeByID[row.ID] = row
	}
	if desktopErr != nil {
		d.desktopCatalog.Range(func(id, row any) bool {
			nativeByID[id.(string)] = row.(protocol.SessionSummary)
			return true
		})
	}
	result := protocol.SessionsList{
		Sessions: d.mergeCatalog(nativeByID, acpRows),
		Engines: []protocol.EngineStatus{engineStatus(protocol.EngineACP, d.acp.Available()),
			engineStatus(protocol.EngineDesktop, desktopErr)},
	}
	for i := range result.Sessions {
		d.fillContextWindow(ctx, &result.Sessions[i])
	}
	return result
}

func (d *daemon) fillContextWindow(ctx context.Context, summary *protocol.SessionSummary) {
	if summary.Model == "" || summary.Usage == nil || summary.Usage.Latest == nil || summary.Usage.Latest.ContextWindow != 0 {
		return
	}
	if window := d.desktop.ModelWindow(ctx, summary.Model); window > 0 {
		usage := *summary.Usage
		latest := *usage.Latest
		latest.ContextWindow = window
		usage.Latest = &latest
		summary.Usage = &usage
	}
}

func (d *daemon) mergeCatalog(nativeByID map[string]protocol.SessionSummary, acpRows []protocol.SessionSummary) []protocol.SessionSummary {
	byID := make(map[string]protocol.SessionSummary, len(nativeByID)+len(acpRows))
	for id, row := range nativeByID {
		byID[id] = d.mergeSession(row, protocol.SessionSummary{})
	}
	for _, row := range acpRows {
		byID[row.ID] = d.mergeSession(nativeByID[row.ID], row)
	}
	result := make([]protocol.SessionSummary, 0, len(byID))
	for _, row := range byID {
		result = append(result, row)
	}
	sort.Slice(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.UpdatedAt.Equal(right.UpdatedAt) {
			return left.ID < right.ID
		}
		return left.UpdatedAt.After(right.UpdatedAt)
	})
	return result
}

func (d *daemon) ensureSession(ctx context.Context, current unifiedSession) (protocol.SessionSummary, error) {
	if d.acp.IsLoaded(current.acp.ID) {
		return d.acp.Get(current.acp.ID)
	}
	hint := d.mergeSession(current.desktop, current.acp)
	if current.desktop.Status == protocol.StatusRunning && !d.acp.IsRunning(hint.ID) {
		return protocol.SessionSummary{}, failure(protocol.CodeBusy, "session is running in Antigravity Desktop")
	}
	var cwd string
	if paths, err := d.acp.DiscoverCWDs(ctx); err == nil {
		cwd = paths[hint.ID]
	}
	if !existingWorkspace(cwd) {
		cwd = hint.ProjectPath
	}
	if !existingWorkspace(cwd) {
		// Unprompted phone sessions may be absent from the native catalog.
		cwd = current.acp.CWD
	}
	if !existingWorkspace(cwd) {
		cwd = d.workspaces[0].Path
	}
	return d.acp.EnsureLoaded(ctx, hint.ID, cwd, hint)
}

func (d *daemon) getSession(ctx context.Context, current unifiedSession, limit int, desktopRunning bool, before *int) (protocol.SessionDetail, error) {
	summary := d.mergeSession(current.desktop, current.acp)
	acpRunning := d.acp.IsRunning(summary.ID)
	const historyWindow = 1000 // Larger than the ACP manager's entire cache.
	if current.useNativeDesktop(acpRunning) {
		history, hasMore, start, err := d.desktop.HistoryPageContext(ctx, summary.ID, limit, before)
		if err != nil {
			return protocol.SessionDetail{}, err
		}
		d.fillContextWindow(ctx, &summary)
		baseIndex := 0
		if start != nil {
			baseIndex = *start
		}
		pending := d.pendingDesktopInteractions(ctx, current.desktop, before)
		if before == nil {
			if cached := d.acp.CachedHistory(summary.ID, historyWindow); len(cached) > 0 {
				merged := mergeSessionHistory(history, cached, 0)
				detail := sessionDetailWithPending(summary, merged, false, 0, pending)
				if !detail.HistoryTruncated {
					// Older pages contain only Desktop events. Keep their
					// cursor in Desktop offsets even when this page has ACP events.
					detail.HasMoreHistory, detail.HistoryTruncated, detail.NextBeforeIndex = hasMore, hasMore, start
					return detail, nil
				}
			}
		}
		return sessionDetailWithPending(summary, history, hasMore, baseIndex, pending), nil
	}
	if current.desktop.ID != "" && !acpRunning && d.desktop.Health(ctx) == nil {
		return protocol.SessionDetail{}, current.desktopErr
	}
	if before == nil && !desktopRunning {
		loaded, err := d.ensureSession(ctx, current)
		if err == nil {
			current.acp = loaded
			summary = d.mergeSession(current.desktop, loaded)
		} else if current.desktop.ID == "" || (!errors.Is(err, acp.ErrUnavailable) && !errors.Is(err, acp.ErrNotFound)) {
			return protocol.SessionDetail{}, err
		}
	}
	var desktopHistory []protocol.TimelineEvent
	if current.desktop.ID != "" {
		var err error
		desktopHistory, err = d.desktop.HistoryEvents(ctx, summary.ID)
		if err != nil {
			return protocol.SessionDetail{}, err
		}
	}
	acpHistory := d.acp.CachedHistory(summary.ID, historyWindow)
	// Prefer the native transcript plus cached ACP turns. Loading a replay
	// replaces that cache with untimed events, including unflushed live turns.
	if before == nil && len(desktopHistory) == 0 && !desktopRunning && !d.acp.IsRunning(summary.ID) && d.acp.IsLoaded(summary.ID) {
		loadedHistory, err := d.acp.History(ctx, summary.ID, historyWindow)
		if err == nil {
			acpHistory = loadedHistory
		} else if len(acpHistory) == 0 {
			return protocol.SessionDetail{}, err
		}
	}
	d.fillContextWindow(ctx, &summary)
	history := mergeSessionHistory(desktopHistory, acpHistory, 0)
	end := len(history)
	if before != nil {
		end = min(max(0, *before), end)
	}
	start := max(0, end-limit)
	return sessionDetail(summary, history[start:end], start > 0, start), nil
}

func (d *daemon) pendingDesktopInteractions(ctx context.Context, session protocol.SessionSummary, before *int) []protocol.TimelineEvent {
	if before != nil || session.ID == "" {
		return nil
	}
	if session.Status != protocol.StatusRunning || session.Archived {
		return []protocol.TimelineEvent{}
	}
	pending, err := d.desktop.PendingInteractions(ctx, session.ID)
	if err != nil {
		return nil
	}
	if pending == nil {
		return []protocol.TimelineEvent{}
	}
	return pending
}

func (d *daemon) update(ctx context.Context, current unifiedSession, input protocol.SessionUpdate, desktopRunning bool) (protocol.SessionSummary, error) {
	summary := d.mergeSession(current.desktop, current.acp)
	acpRunning := d.acp.IsRunning(summary.ID)
	native := current.useNativeDesktop(acpRunning)
	if desktopRunning {
		// The preset is a Desktop annotation and can be changed between steps.
		presetOnly := (input.Mode != nil || input.ApprovalPolicy != nil) &&
			input.Title == nil && input.Archived == nil && input.Model == nil && input.Effort == nil
		if !native || !presetOnly {
			return protocol.SessionSummary{}, failure(protocol.CodeBusy, "session is running in Antigravity Desktop")
		}
	}
	if native {
		return d.updateDesktop(ctx, current.desktop, summary, input)
	}
	if current.desktop.ID != "" && !acpRunning && d.desktop.Health(ctx) == nil {
		return summary, current.desktopErr
	}
	metadata := protocol.SessionUpdate{Title: input.Title, Archived: input.Archived}
	writeMetadata := current.desktop.ID != "" && (metadata.Title != nil || metadata.Archived != nil)
	if writeMetadata && current.desktopErr != nil {
		return summary, current.desktopErr
	}
	if writeMetadata {
		input.Title, input.Archived = nil, nil
	}
	if input.Mode != nil {
		if mode, approval, ok := acpModeOverride(*input.Mode); ok {
			input.Mode, input.ApprovalPolicy = &mode, &approval
		}
	}
	if input.Model != nil || input.Effort != nil || input.Mode != nil || input.ApprovalPolicy != nil || input.Title != nil || input.Archived != nil {
		if _, err := d.ensureSession(ctx, current); err != nil {
			return summary, err
		}
		updated, err := d.acp.Update(ctx, summary.ID, input)
		if err != nil {
			return summary, err
		}
		current.acp = updated
	}
	if writeMetadata {
		updated, err := d.desktop.Update(ctx, summary.ID, metadata)
		if err != nil {
			return summary, err
		}
		current.desktop = updated
		d.desktopCatalog.Store(summary.ID, updated)
		d.acp.InvalidateDiscovery()
		if _, err := d.acp.Get(summary.ID); err == nil {
			local, err := d.acp.Update(ctx, summary.ID, metadata)
			if err != nil {
				d.publishSummary(d.mergeSession(updated, current.acp))
				return summary, err
			}
			current.acp = local
		}
	}
	summary = d.mergeSession(current.desktop, current.acp)
	d.publishSummary(summary)
	return summary, nil
}

func (d *daemon) updateDesktop(ctx context.Context, native, summary protocol.SessionSummary, input protocol.SessionUpdate) (protocol.SessionSummary, error) {
	if input.Mode != nil && !desktop.SupportsMode(*input.Mode) {
		return summary, failure(protocol.CodeUnsupported, "execution mode is unavailable in Antigravity Desktop")
	}
	if input.ApprovalPolicy != nil && !input.ApprovalPolicy.Valid() {
		return summary, failure(protocol.CodeBadRequest, "invalid approval policy")
	}
	var mode string
	if input.Mode != nil {
		mode = *input.Mode
		if mode == "" {
			mode = "default"
		}
	} else if input.ApprovalPolicy != nil {
		mode = "default"
		if *input.ApprovalPolicy == protocol.ApprovalAuto {
			mode = "turbo"
		}
	}
	if input.Title != nil || input.Archived != nil {
		metadata := protocol.SessionUpdate{Title: input.Title, Archived: input.Archived}
		updated, err := d.desktop.Update(ctx, native.ID, metadata)
		if err != nil {
			return summary, err
		}
		native = updated
		d.desktopCatalog.Store(native.ID, native)
	}
	if mode != "" {
		if err := d.desktop.SetPermissionPreset(ctx, native.ID, mode); err != nil {
			return d.mergeSession(native, protocol.SessionSummary{}), err
		}
		native.Mode, native.ApprovalPolicy = mode, desktop.ApprovalForMode(mode)
		d.desktopCatalog.Store(native.ID, native)
	}
	if input.Model != nil || input.Effort != nil {
		modelID, effort := summary.Model, ""
		if input.Model != nil {
			modelID = *input.Model
		}
		if input.Effort != nil {
			effort = *input.Effort
		}
		model, resolvedEffort := d.resolveDesktopModel(ctx, modelID, effort)
		if model.ID == "" {
			d.desktopModels.Delete(native.ID)
		} else {
			d.desktopModels.Store(native.ID, desktopModelOverride{model: model, effort: resolvedEffort})
		}
	}
	summary = d.mergeSession(native, protocol.SessionSummary{})
	summary.UpdatedAt = time.Now().UTC()
	d.publishSummary(summary)
	return summary, nil
}

func acpModeOverride(mode string) (string, protocol.ApprovalPolicy, bool) {
	switch mode {
	case "request-review":
		return "default", protocol.ApprovalAsk, true
	case "turbo":
		return "auto", protocol.ApprovalAuto, true
	default:
		return "", "", false
	}
}

func (d *daemon) send(ctx context.Context, current unifiedSession, text string, refs []protocol.AttachmentRef) error {
	summary := d.mergeSession(current.desktop, current.acp)
	acpRunning := d.acp.IsRunning(summary.ID)
	if acpRunning {
		return acp.ErrBusy
	}
	if current.useNativeDesktop(acpRunning) {
		return d.sendDesktop(ctx, summary, text, refs)
	}
	if current.desktop.ID != "" && d.desktop.Health(ctx) == nil {
		return current.desktopErr
	}
	if current.desktop.Status == protocol.StatusRunning {
		return failure(protocol.CodeBusy, "session is running in Antigravity Desktop")
	}
	loaded, err := d.ensureSession(ctx, current)
	if err != nil {
		if !errors.Is(err, acp.ErrUnavailable) || current.desktop.ID == "" || current.desktopErr != nil {
			return err
		}
		return d.sendDesktop(ctx, summary, text, refs)
	}
	summary = d.mergeSession(current.desktop, loaded)
	saved, err := d.attachments.save(ctx, summary, refs)
	if err != nil {
		return err
	}
	if len(refs) != 0 && current.desktop.ID != "" {
		// A GUI turn can start while the bridge is pulling attachments.
		if latest, err := d.desktop.Get(ctx, summary.ID); err == nil && latest.Status == protocol.StatusRunning {
			return failure(protocol.CodeBusy, "session is running in Antigravity Desktop")
		}
	}
	if !d.turns.claim(summary.ID) {
		return acp.ErrBusy
	}
	err = d.acp.SendWithAttachments(ctx, summary.ID, text, saved)
	if err != nil && !d.acp.IsRunning(summary.ID) {
		d.turns.finish(summary.ID)
	}
	return err
}

func (d *daemon) sendDesktop(ctx context.Context, summary protocol.SessionSummary, text string, refs []protocol.AttachmentRef) error {
	saved, err := d.attachments.save(ctx, summary, refs)
	if err != nil {
		return err
	}
	return d.desktop.SendWithAttachmentsAndModel(ctx, summary.ID, text, saved, d.desktopModel(summary.ID).model.ID)
}

func (d *daemon) deleteSession(ctx context.Context, current unifiedSession, id string, running bool) error {
	if running {
		return failure(protocol.CodeBusy, "session has an active turn")
	}
	if current.desktop.ID != "" && current.desktopErr != nil {
		return current.desktopErr
	}
	if err := d.acp.Delete(ctx, id); err != nil && !errors.Is(err, acp.ErrNotFound) {
		return err
	}
	if current.desktop.ID != "" {
		if err := d.desktop.Delete(ctx, id); err != nil && !errors.Is(err, desktop.ErrNotFound) {
			return err
		}
		d.desktopCatalog.Delete(id)
	}
	d.desktopModels.Delete(id)
	d.turns.mu.Lock()
	delete(d.turns.state, id)
	d.turns.mu.Unlock()
	summary := d.mergeSession(current.desktop, current.acp)
	summary.Status, summary.UpdatedAt = protocol.StatusDeleted, time.Now().UTC()
	d.publishSummary(summary)
	return nil
}

func existingWorkspace(cwd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	info, err := os.Stat(cwd)
	return err == nil && info.IsDir()
}

type ownershipState uint8

const (
	ownedByACP ownershipState = iota + 1
	drainingDesktop
)

type turnOwnership struct {
	mu    sync.Mutex
	state map[string]ownershipState
}

func (o *turnOwnership) claim(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state[id] == ownedByACP {
		return false
	}
	if o.state == nil {
		o.state = make(map[string]ownershipState)
	}
	o.state[id] = ownedByACP
	return true
}

func (o *turnOwnership) finish(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state[id] == ownedByACP {
		o.state[id] = drainingDesktop
	}
}

func (d *daemon) suppressDesktop(id string, running bool) bool {
	d.turns.mu.Lock()
	defer d.turns.mu.Unlock()
	state := d.turns.state[id]
	if state == drainingDesktop && !running {
		delete(d.turns.state, id)
	}
	return state != 0
}

func (d *daemon) desktopSuppressed(id string) bool {
	d.turns.mu.Lock()
	defer d.turns.mu.Unlock()
	return d.turns.state[id] != 0
}
