// Package desktop integrates the locally running Antigravity Desktop hub.
package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/engineprompt"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	conversationService = "/product.v1.ConversationService/"
	languageService     = "/exa.language_server_pb.LanguageServerService/"
	maxResponseBytes    = 16 << 20
	discoveryInterval   = 5 * time.Second
)

var (
	ErrUnavailable  = errors.New("Desktop hub unavailable")
	ErrNotFound     = errors.New("Desktop conversation not found")
	ErrInvalidInput = errors.New("invalid Desktop input")
	ErrUnsupported  = errors.New("unsupported Desktop operation")
)

type hub struct {
	PID        int    `json:"pid"`
	HTTPPort   int    `json:"httpPort"`
	Version    string `json:"lsVersion"`
	CSRFToken  string `json:"csrfToken"`
	verifiedAt time.Time
}

type Client struct {
	root string
	http *http.Client

	mu     sync.Mutex
	active *hub

	projectsMu      sync.Mutex
	projects        map[string]protocol.ProjectInfo
	projectsChecked time.Time
	projectsErr     error

	telemetry           telemetryCache
	pendingInteractions sync.Map
	cancelMu            sync.Mutex
	cancelledRuns       map[string]time.Time
}

// New uses the specified home directory, or the current user's home when empty.
func New(home string) *Client {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	client := &Client{
		http: &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				DialContext: (&net.Dialer{Timeout: 750 * time.Millisecond}).DialContext,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if home != "" {
		client.root = filepath.Join(home, ".gemini", "antigravity")
	}
	return client
}

type conversation struct {
	ID       string `json:"id"`
	Metadata struct {
		CreateTime time.Time `json:"createTime"`
		ProjectID  string    `json:"projectId"`
	} `json:"metadata"`
	Annotations map[string]json.RawMessage `json:"annotations"`
	State       struct {
		RunState   string    `json:"runState"`
		UpdateTime time.Time `json:"updateTime"`
	} `json:"state"`
}

func (c conversation) summary() protocol.SessionSummary {
	var title, preset string
	var archived bool
	_ = json.Unmarshal(c.Annotations["title"], &title)
	_ = json.Unmarshal(c.Annotations["archived"], &archived)
	_ = json.Unmarshal(c.Annotations["permissionPreset"], &preset)
	mode := "default"
	for _, entry := range permissionPresets {
		if entry.preset == preset {
			mode = entry.mode
			break
		}
	}
	status := protocol.StatusIdle
	if c.State.RunState == "RUN_STATE_RUNNING" {
		status = protocol.StatusRunning
	}
	projectID := c.Metadata.ProjectID
	if projectID == outsideProject {
		projectID = ""
	}
	return protocol.SessionSummary{
		ID: c.ID, Engine: protocol.EngineDesktop, Title: title,
		ProjectID: projectID, Archived: archived, Status: status,
		CreatedAt: c.Metadata.CreateTime, UpdatedAt: c.State.UpdateTime, Mode: mode,
		AvailableModes: AvailableModes(), ApprovalPolicy: ApprovalForMode(mode),
	}
}

type listRequest struct {
	PageSize        int    `json:"pageSize"`
	IncludeArchived bool   `json:"includeArchived"`
	PageToken       string `json:"pageToken,omitempty"`
}

type listResponse struct {
	Conversations []conversation `json:"conversations"`
	NextPageToken string         `json:"nextPageToken"`
}

type conversationRequest struct {
	ID string `json:"conversationId"`
}

func validateID(id string) error {
	if id == "" || len(id) > 128 || strings.IndexFunc(id, func(char rune) bool {
		return !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_')
	}) >= 0 {
		return fmt.Errorf("%w: invalid conversation ID", ErrInvalidInput)
	}
	return nil
}

// Health verifies that a locally discoverable Desktop hub is available.
func (c *Client) Health(ctx context.Context) error {
	_, err := c.hubFor(ctx)
	return err
}

func (c *Client) List(ctx context.Context) ([]protocol.SessionSummary, error) {
	return c.listSummaries(ctx, false)
}

// ListAll also returns archived conversations for the shared session catalog.
func (c *Client) ListAll(ctx context.Context) ([]protocol.SessionSummary, error) {
	return c.listSummaries(ctx, true)
}

func (c *Client) listSummaries(ctx context.Context, includeArchived bool) ([]protocol.SessionSummary, error) {
	conversations, err := c.listConversations(ctx, includeArchived)
	if err != nil {
		return nil, err
	}
	sessions := make([]protocol.SessionSummary, 0, len(conversations))
	var index map[string]protocol.ProjectInfo
	if slices.ContainsFunc(conversations, func(item conversation) bool {
		return item.Metadata.ProjectID != "" && item.Metadata.ProjectID != outsideProject
	}) {
		index, _ = c.projectIndex(ctx)
	}
	for _, item := range conversations {
		sessions = append(sessions, c.withUsage(ctx, applyProject(item.summary(), index)))
	}
	return sessions, nil
}

func (c *Client) list(ctx context.Context) ([]conversation, error) {
	return c.listConversations(ctx, false)
}

func (c *Client) listConversations(ctx context.Context, includeArchived bool) ([]conversation, error) {
	request := listRequest{PageSize: 50, IncludeArchived: includeArchived}
	seen := make(map[string]bool)
	conversations := make([]conversation, 0)
	for {
		var response listResponse
		if err := c.rpc(ctx, conversationService, "ListConversations", request, &response, true); err != nil {
			return nil, err
		}
		for _, item := range response.Conversations {
			if err := validateID(item.ID); err != nil {
				return nil, fmt.Errorf("Desktop ListConversations: %w", err)
			}
		}
		conversations = append(conversations, response.Conversations...)
		if response.NextPageToken == "" {
			return conversations, nil
		}
		if seen[response.NextPageToken] {
			return nil, fmt.Errorf("%w: Desktop repeated a pagination token", ErrUnavailable)
		}
		seen[response.NextPageToken] = true
		request.PageToken = response.NextPageToken
	}
}

func (c *Client) Get(ctx context.Context, id string) (protocol.SessionSummary, error) {
	item, err := c.get(ctx, id)
	if err != nil {
		return protocol.SessionSummary{}, err
	}
	return c.withUsage(ctx, c.resolveProject(ctx, item.summary())), nil
}

func (c *Client) get(ctx context.Context, id string) (conversation, error) {
	var item conversation
	if err := validateID(id); err != nil {
		return item, err
	}
	if err := c.rpc(ctx, conversationService, "GetConversation", conversationRequest{id}, &item, true); err != nil {
		return item, err
	}
	if item.ID != id {
		return item, fmt.Errorf("%w: Desktop GetConversation returned a different ID", ErrUnavailable)
	}
	return item, nil
}

func (c *Client) Create(ctx context.Context, input protocol.SessionCreate) (protocol.SessionSummary, error) {
	if input.Mode != "" || input.Effort != "" || input.ApprovalPolicy != "" {
		return protocol.SessionSummary{}, fmt.Errorf("%w: Desktop controls its own mode, effort, and approval settings", ErrUnsupported)
	}
	if input.CWD != "" {
		return protocol.SessionSummary{}, fmt.Errorf("%w: Desktop creation uses projectId and environmentId", ErrUnsupported)
	}
	request := struct {
		Title         string `json:"title,omitempty"`
		Model         string `json:"model,omitempty"`
		ProjectID     string `json:"projectId,omitempty"`
		EnvironmentID string `json:"environmentId,omitempty"`
	}{input.Title, input.Model, input.ProjectID, input.EnvironmentID}
	var response struct {
		Conversation conversation `json:"conversation"`
	}
	if err := c.rpc(ctx, conversationService, "CreateConversation", request, &response, false); err != nil {
		return protocol.SessionSummary{}, err
	}
	if err := validateID(response.Conversation.ID); err != nil {
		return protocol.SessionSummary{}, fmt.Errorf("%w: Desktop CreateConversation returned an invalid ID", ErrUnavailable)
	}
	result := c.resolveProject(ctx, response.Conversation.summary())
	result.Model = input.Model
	return result, nil
}

func (c *Client) Update(ctx context.Context, id string, input protocol.SessionUpdate) (protocol.SessionSummary, error) {
	if input.Model != nil || input.Mode != nil || input.Effort != nil || input.ApprovalPolicy != nil {
		return protocol.SessionSummary{}, fmt.Errorf("%w: Desktop does not expose per-conversation model or reasoning effort updates", ErrUnsupported)
	}
	item, err := c.get(ctx, id)
	if err != nil {
		return protocol.SessionSummary{}, err
	}
	if input.Title == nil && input.Archived == nil {
		return c.withUsage(ctx, c.resolveProject(ctx, item.summary())), nil
	}
	if item.Annotations == nil {
		item.Annotations = make(map[string]json.RawMessage)
	}
	if input.Title != nil {
		item.Annotations["title"] = protocol.JSON(*input.Title)
	}
	if input.Archived != nil {
		item.Annotations["archived"] = protocol.JSON(*input.Archived)
	}
	request := struct {
		ID          string                     `json:"conversationId"`
		Annotations map[string]json.RawMessage `json:"annotations"`
	}{id, item.Annotations}
	var updated conversation
	if err := c.rpc(ctx, conversationService, "UpdateConversation", request, &updated, false); err != nil {
		return protocol.SessionSummary{}, err
	}
	if updated.ID != id {
		return protocol.SessionSummary{}, fmt.Errorf("%w: Desktop UpdateConversation returned a different ID", ErrUnavailable)
	}
	return c.withUsage(ctx, c.resolveProject(ctx, updated.summary())), nil
}

func (c *Client) Delete(ctx context.Context, id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	if err := c.rpc(ctx, conversationService, "DeleteConversation", conversationRequest{id}, nil, false); err != nil {
		return err
	}
	c.telemetry.sessions.Delete(id)
	return nil
}

func (c *Client) Send(ctx context.Context, id, text string) error {
	return c.SendWithAttachments(ctx, id, text, nil)
}

// SendWithAttachments delivers saved paths and bounded inline images to Desktop.
func (c *Client) SendWithAttachments(ctx context.Context, id, text string, attachments []protocol.AttachmentRef) error {
	return c.SendWithAttachmentsAndModel(ctx, id, text, attachments, "")
}

var permissionPresets = [...]struct{ mode, preset string }{
	{"request-review", "AGENT_PERMISSION_PRESET_REQUEST_REVIEW"},
	{"default", "AGENT_PERMISSION_PRESET_DEFAULT"},
	{"auto", "AGENT_PERMISSION_PRESET_AUTO"},
	{"turbo", "AGENT_PERMISSION_PRESET_TURBO"},
}

// AvailableModes lists Desktop's per-conversation execution choices.
func AvailableModes() []string {
	modes := make([]string, 0, len(permissionPresets))
	for _, entry := range permissionPresets {
		modes = append(modes, entry.mode)
	}
	return modes
}

// SupportsMode reports whether Desktop can handle the requested execution mode.
func SupportsMode(mode string) bool {
	return mode == "" || permissionPreset(mode) != ""
}

// ApprovalForMode reflects the Desktop execution preset in the session protocol.
func ApprovalForMode(mode string) protocol.ApprovalPolicy {
	if mode == "auto" || mode == "turbo" {
		return protocol.ApprovalAuto
	}
	return protocol.ApprovalAsk
}

func permissionPreset(mode string) string {
	for _, entry := range permissionPresets {
		if entry.mode == mode {
			return entry.preset
		}
	}
	return ""
}

// SetPermissionPreset merges the execution preset into the Desktop conversation.
func (c *Client) SetPermissionPreset(ctx context.Context, id, mode string) error {
	if err := validateID(id); err != nil {
		return err
	}
	preset := permissionPreset(mode)
	if preset == "" {
		return fmt.Errorf("%w: unknown Desktop mode %q", ErrInvalidInput, mode)
	}
	request := struct {
		ID               string            `json:"cascadeId"`
		Annotations      map[string]string `json:"annotations"`
		MergeAnnotations bool              `json:"mergeAnnotations"`
	}{id, map[string]string{"permissionPreset": preset}, true}
	return c.rpc(ctx, languageService, "UpdateConversationAnnotations", request, nil, false)
}

// SendWithAttachmentsAndModel selects a model for the Desktop turn when available.
func (c *Client) SendWithAttachmentsAndModel(ctx context.Context, id, text string, attachments []protocol.AttachmentRef, modelID string) error {
	if err := validateID(id); err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" && len(attachments) == 0 {
		return fmt.Errorf("%w: message text or an attachment is required", ErrInvalidInput)
	}
	type item struct {
		Text string `json:"text"`
	}
	type mediaItem struct {
		MimeType    string `json:"mimeType"`
		InlineData  []byte `json:"inlineData"`
		DisplayName string `json:"displayName"`
	}
	type requestedModel struct {
		Model json.RawMessage `json:"model"`
	}
	type cascadeConfig struct {
		PlannerConfig struct {
			RequestedModel *requestedModel `json:"requestedModel,omitempty"`
		} `json:"plannerConfig"`
	}
	var media []mediaItem
	var nonInline []protocol.AttachmentRef
	var mediaBudget int64 = protocol.MaxAttachmentBytes
	for _, attachment := range attachments {
		image, err := engineprompt.InlineImage(attachment, mediaBudget)
		if err != nil {
			return err
		}
		if len(image) == 0 {
			nonInline = append(nonInline, attachment)
			continue
		}
		media = append(media, mediaItem{MimeType: attachment.MimeType, InlineData: image, DisplayName: attachment.Name})
		mediaBudget -= int64(len(image))
	}
	if len(nonInline) == 0 && strings.TrimSpace(text) == "" {
		text = ""
	}
	var config *cascadeConfig
	nativeModel := bytes.TrimSpace(c.describeModel(ctx, modelID).Model)
	hasNativeModel := len(nativeModel) != 0 && ((nativeModel[0] == '"' && len(nativeModel) > 2) ||
		nativeModel[0] >= '0' && nativeModel[0] <= '9' || nativeModel[0] == '-')
	if hasNativeModel {
		config = new(cascadeConfig)
		config.PlannerConfig.RequestedModel = &requestedModel{Model: nativeModel}
	}
	request := struct {
		ID     string         `json:"cascadeId"`
		Items  []item         `json:"items"`
		Media  []mediaItem    `json:"media,omitempty"`
		Config *cascadeConfig `json:"cascadeConfig,omitempty"`
	}{id, []item{{Text: engineprompt.WithDesktopFileAttachments(text, nonInline)}}, media, config}
	return c.rpc(ctx, languageService, "SendUserCascadeMessage", request, nil, false)
}

func (c *Client) Cancel(ctx context.Context, id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	request := struct {
		ID string `json:"cascadeId"`
	}{id}
	c.cancelMu.Lock()
	defer c.cancelMu.Unlock()
	requestedAt := time.Now()
	if err := c.rpc(ctx, languageService, "CancelCascadeInvocation", request, nil, false); err != nil {
		return err
	}
	if c.cancelledRuns == nil {
		c.cancelledRuns = make(map[string]time.Time)
	}
	c.cancelledRuns[id] = requestedAt
	return nil
}

func (c *Client) takeRunCancellation(id string, startedAt time.Time) bool {
	c.cancelMu.Lock()
	defer c.cancelMu.Unlock()
	requestedAt, cancelled := c.cancelledRuns[id]
	delete(c.cancelledRuns, id)
	return cancelled && (startedAt.IsZero() || !requestedAt.Before(startedAt))
}

func (c *Client) hubFor(ctx context.Context) (*hub, error) {
	c.mu.Lock()
	active := c.active
	c.mu.Unlock()
	if active != nil && time.Since(active.verifiedAt) < discoveryInterval {
		return active, nil
	}
	return c.discover(ctx)
}

func (c *Client) discover(ctx context.Context) (*hub, error) {
	if c.root == "" {
		return nil, fmt.Errorf("%w: user home is unavailable", ErrUnavailable)
	}
	directory := filepath.Join(c.root, "daemon")
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var files []os.FileInfo
	for _, entry := range entries {
		matched, _ := filepath.Match("hub_*.json", entry.Name())
		if !matched || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() <= 16<<10 {
			files = append(files, info)
		}
	}
	slices.SortFunc(files, func(left, right os.FileInfo) int {
		if order := right.ModTime().Compare(left.ModTime()); order != 0 {
			return order
		}
		return strings.Compare(left.Name(), right.Name())
	})
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(filepath.Join(directory, file.Name()))
		if err != nil {
			continue
		}
		var candidate hub
		if json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &candidate) != nil ||
			candidate.HTTPPort < 1 || candidate.HTTPPort > 65535 || candidate.CSRFToken == "" || !processAlive(candidate.PID) {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, time.Second)
		var response listResponse
		err = c.request(probe, &candidate, conversationService, "ListConversations", listRequest{PageSize: 50}, &response)
		cancel()
		if err != nil {
			continue
		}
		candidate.verifiedAt = time.Now()
		c.mu.Lock()
		c.active = &candidate
		c.mu.Unlock()
		return &candidate, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: no running hub answered ListConversations", ErrUnavailable)
}

func (c *Client) rpc(ctx context.Context, service, method string, input, output any, readOnly bool) error {
	h, err := c.hubFor(ctx)
	if err != nil {
		return err
	}
	err = c.request(ctx, h, service, method, input, output)
	if !errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
		return err
	}
	c.mu.Lock()
	if c.active == h {
		c.active = nil
	}
	c.mu.Unlock()
	if !readOnly {
		return err
	}
	h, discoveryErr := c.hubFor(ctx)
	if discoveryErr != nil {
		return discoveryErr
	}
	return c.request(ctx, h, service, method, input, output)
}

func (c *Client) request(ctx context.Context, h *hub, service, method string, input, output any) error {
	endpoint := "http://127.0.0.1:" + strconv.Itoa(h.HTTPPort) + service + method
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(protocol.JSON(input)))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Connect-Protocol-Version", "1")
	request.Header.Set("x-antigravity-csrf-token", h.CSRFToken)
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %s: %v", ErrUnavailable, method, err)
	}
	defer response.Body.Close()
	if trajectory, ok := output.(interface{ decode(io.Reader) error }); ok && response.StatusCode >= 200 && response.StatusCode < 300 {
		// Long Desktop conversations can exceed the ordinary RPC body limit.
		if err := trajectory.decode(response.Body); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: invalid %s response: %v", ErrUnavailable, method, err)
		}
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return fmt.Errorf("%w: cannot read %s response", ErrUnavailable, method)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return responseError(method, response.StatusCode, data)
	}
	if output != nil && (len(bytes.TrimSpace(data)) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) || json.Unmarshal(data, output) != nil) {
		return fmt.Errorf("%w: invalid %s response", ErrUnavailable, method)
	}
	return nil
}

func responseError(method string, status int, data []byte) error {
	var connect struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data, &connect)
	cause := ErrUnavailable
	switch {
	case connect.Code == "not_found":
		cause = ErrNotFound
	case connect.Code == "invalid_argument" || status == http.StatusBadRequest:
		cause = ErrInvalidInput
	case connect.Code == "unimplemented" || status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		cause = ErrUnsupported
	}
	if connect.Code != "" {
		return fmt.Errorf("%w: %s returned HTTP %d (%s)", cause, method, status, connect.Code)
	}
	return fmt.Errorf("%w: %s returned HTTP %d", cause, method, status)
}
