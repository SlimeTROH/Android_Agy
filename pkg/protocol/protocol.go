// Package protocol defines the versioned AndroidAgy wire format.
package protocol

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const Version = 1

const MaxFrameBytes = 2 << 20
const MaxEncryptedPlaintextBytes = MaxFrameBytes*3/4 - 8192

const MaxAttachmentBytes = 20 << 20
const MaxEncryptedAttachmentBytes = MaxAttachmentBytes + 64
const EncryptedAttachmentName = "encrypted.bin"
const EncryptedAttachmentMIME = "application/octet-stream"

const (
	HeaderHostID        = "X-AGY-Host-ID"
	HeaderHostName      = "X-AGY-Host-Name"
	HeaderEnrollmentKey = "X-AGY-Enrollment-Key"
)

type EnvelopeType string

const (
	TypeRequest  EnvelopeType = "request"
	TypeResponse EnvelopeType = "response"
	TypeEvent    EnvelopeType = "event"
)

const (
	MethodSessionsList        = "sessions.list"
	MethodSessionsGet         = "sessions.get"
	MethodSessionsWatch       = "sessions.watch"
	MethodSessionsCreate      = "sessions.create"
	MethodSessionsSend        = "sessions.send"
	MethodSessionsCancel      = "sessions.cancel"
	MethodSessionsUpdate      = "sessions.update"
	MethodSessionsDelete      = "sessions.delete"
	MethodSessionsSetApproval = "sessions.set_approval_policy"
	MethodPermissionRespond   = "permission.respond"
	MethodModelsList          = "models.list"
	MethodWorkspacesList      = "workspaces.list"
	MethodProjectsList        = "projects.list"
	MethodCommandsList        = "commands.list"
	MethodFilesList           = "files.list"
	MethodFilesDownload       = "files.download"
	MethodQuotaGet            = "quota.get"
	MethodHostStatus          = "host.status"
	MethodHostScreenshot      = "host.screenshot"
	MethodTimelineEvent       = "timeline.event"
	MethodSessionStatus       = "session.status"
	MethodEventsReplay        = "events.replay"
	MethodEncryptedFrame      = "e2ee.frame"
)

const (
	CodeBadRequest      = "bad_request"
	CodeUnauthorized    = "unauthorized"
	CodeForbidden       = "forbidden"
	CodeNotFound        = "not_found"
	CodeConflict        = "conflict"
	CodeHostOffline     = "host_offline"
	CodeUnavailable     = "unavailable"
	CodeInternal        = "internal"
	CodeMethodNotFound  = "method_not_found"
	CodeTimeout         = "timeout"
	CodeUnsupported     = "unsupported"
	CodeBusy            = "busy"
	CodeRateLimited     = "rate_limited"
	CodePayloadTooLarge = "payload_too_large"
)

type Envelope struct {
	Version   int             `json:"v"`
	Type      EnvelopeType    `json:"type"`
	ID        string          `json:"id,omitempty"`
	Method    string          `json:"method"`
	HostID    string          `json:"hostId,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Seq       uint64          `json:"seq,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Error     *WireError      `json:"error,omitempty"`
}

type WireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type EncryptedInner struct {
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId,omitempty"`
	ReqID     string          `json:"reqId,omitempty"`
	Dir       string          `json:"dir"`
	Data      json.RawMessage `json:"data,omitempty"`
	Error     *WireError      `json:"error,omitempty"`
}

// JSON packages a wire payload whose fields are JSON-serializable by definition.
func JSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func (request Envelope) Reply(value any) Envelope {
	return Envelope{
		Version: Version, Type: TypeResponse, ID: request.ID, Method: request.Method,
		HostID: request.HostID, SessionID: request.SessionID, Data: JSON(value),
	}
}

func Failure(request Envelope, code, message string) Envelope {
	response := request.Reply(nil)
	response.Data = nil
	response.Error = &WireError{Code: code, Message: message}
	return response
}

type Engine string

const (
	EngineACP     Engine = "acp"
	EngineDesktop Engine = "desktop"
)

type ApprovalPolicy string

const (
	ApprovalAsk  ApprovalPolicy = "ask"
	ApprovalAuto ApprovalPolicy = "auto"
)

func (policy ApprovalPolicy) Valid() bool {
	return policy == ApprovalAsk || policy == ApprovalAuto
}

const (
	DecisionAllowOnce    = "allow_once"
	DecisionAllowSession = "allow_session"
	DecisionDeny         = "deny"
)

const (
	StatusRunning = "running"
	StatusIdle    = "idle"
	StatusDeleted = "deleted"
	StatusError   = "error"
)

type SessionSummary struct {
	ID                 string         `json:"id"`
	Engine             Engine         `json:"engine"`
	Title              string         `json:"title,omitempty"`
	CWD                string         `json:"cwd,omitempty"`
	Model              string         `json:"model,omitempty"`
	ModelName          string         `json:"modelName,omitempty"`
	ProjectID          string         `json:"projectId,omitempty"`
	ProjectName        string         `json:"projectName,omitempty"`
	ProjectPath        string         `json:"projectPath,omitempty"`
	Archived           bool           `json:"archived,omitempty"`
	Mode               string         `json:"mode,omitempty"`
	Effort             string         `json:"effort,omitempty"`
	ApprovalPolicy     ApprovalPolicy `json:"approvalPolicy,omitempty"`
	Status             string         `json:"status"`
	CreatedAt          time.Time      `json:"createdAt,omitzero"`
	UpdatedAt          time.Time      `json:"updatedAt,omitzero"`
	InitialPromptError string         `json:"initialPromptError,omitempty"`
	Usage              *SessionUsage  `json:"usage,omitempty"`
	AvailableModels    []ModelInfo    `json:"availableModels,omitempty"`
	AvailableEfforts   []string       `json:"availableEfforts,omitempty"`
	AvailableModes     []string       `json:"availableModes,omitempty"`
}

// UsageMetrics records measured engine usage. Missing counters and limits are omitted.
type UsageMetrics struct {
	InputTokens       int64    `json:"inputTokens,omitempty"`
	OutputTokens      int64    `json:"outputTokens,omitempty"`
	CachedReadTokens  int64    `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64    `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int64    `json:"thoughtTokens,omitempty"`
	TotalTokens       int64    `json:"totalTokens,omitempty"`
	ContextTokens     int64    `json:"contextTokens,omitempty"`
	ContextWindow     int64    `json:"contextWindow,omitempty"`
	CacheHitPercent   *float64 `json:"cacheHitPercent,omitempty"`
	TokensPerSecond   *float64 `json:"tokensPerSecond,omitempty"`
	DurationMs        int64    `json:"durationMs,omitempty"`
}

type SessionUsage struct {
	Latest     *UsageMetrics `json:"latest,omitempty"`
	Cumulative *UsageMetrics `json:"cumulative,omitempty"`
	TurnCount  int           `json:"turnCount"`
}

type QuotaSummary struct {
	Description string       `json:"description,omitempty"`
	Groups      []QuotaGroup `json:"groups"`
}

type QuotaGroup struct {
	DisplayName string        `json:"displayName"`
	Description string        `json:"description,omitempty"`
	Buckets     []QuotaBucket `json:"buckets"`
}

type QuotaBucket struct {
	BucketID          string   `json:"bucketId"`
	DisplayName       string   `json:"displayName"`
	Description       string   `json:"description,omitempty"`
	Window            string   `json:"window,omitempty"`
	ResetTime         string   `json:"resetTime,omitempty"`
	RemainingFraction *float64 `json:"remainingFraction,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
}

type EventType string

const (
	EventUserMessage        EventType = "user_message"
	EventThoughtDelta       EventType = "thought_delta"
	EventTextDelta          EventType = "text_delta"
	EventToolCall           EventType = "tool_call"
	EventToolUpdate         EventType = "tool_update"
	EventPlanUpdate         EventType = "plan_update"
	EventDiff               EventType = "diff"
	EventStatusChange       EventType = "status_change"
	EventUsageUpdate        EventType = "usage_update"
	EventPermissionRequest  EventType = "permission_request"
	EventPermissionResponse EventType = "permission_response"
	EventError              EventType = "error"
	EventDone               EventType = "done"
)

type PlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type PlanData struct {
	Steps []PlanStep `json:"steps"`
}

type TimelineEvent struct {
	Type         EventType       `json:"type"`
	SessionID    string          `json:"sessionId"`
	Engine       Engine          `json:"engine"`
	Timestamp    time.Time       `json:"timestamp,omitzero"`
	Text         string          `json:"text,omitempty"`
	Status       string          `json:"status,omitempty"`
	ToolCallID   string          `json:"toolCallId,omitempty"`
	Title        string          `json:"title,omitempty"`
	PermissionID string          `json:"permissionId,omitempty"`
	Decision     string          `json:"decision,omitempty"`
	ErrorCode    string          `json:"errorCode,omitempty"`
	StepIndex    *int64          `json:"stepIndex,omitempty"`
	Source       string          `json:"source,omitempty"`
	Model        string          `json:"model,omitempty"`
	ModelName    string          `json:"modelName,omitempty"`
	InputTokens  *int64          `json:"inputTokens,omitempty"`
	OutputTokens *int64          `json:"outputTokens,omitempty"`
	Usage        *UsageMetrics   `json:"usage,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
}

type HostInfo struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Online   bool      `json:"online"`
	LastSeen time.Time `json:"lastSeen,omitzero"`
	Mode     string    `json:"mode,omitempty"`
}

type EngineStatus struct {
	Engine    Engine `json:"engine"`
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty"`
}

type HostStatus struct {
	Host    HostInfo       `json:"host"`
	Engines []EngineStatus `json:"engines"`
}

type HostScreenshotRequest struct {
	Display  int `json:"display,omitempty"`
	MaxWidth int `json:"maxWidth,omitempty"`
	Quality  int `json:"quality,omitempty"`
}

type HostScreenshotResponse struct {
	MimeType     string    `json:"mimeType"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	Display      int       `json:"display"`
	DisplayCount int       `json:"displayCount"`
	SizeBytes    int       `json:"sizeBytes"`
	CapturedAt   time.Time `json:"capturedAt"`
	DataBase64   string    `json:"dataBase64"`
}

type ModelInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Engine Engine `json:"engine"`
}

type WorkspaceInfo struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type ProjectInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Path         string `json:"path,omitempty"`
	Engine       Engine `json:"engine"`
	SessionCount int    `json:"sessionCount"`
}

type ProjectList struct {
	Projects []ProjectInfo `json:"projects"`
}

type CommandInfo struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Category     string `json:"category"`
	Source       string `json:"source"`
	ArgumentHint string `json:"argumentHint,omitempty"`
}

type CommandsListRequest struct {
	CWD string `json:"cwd,omitempty"`
}

type CommandsList struct {
	Commands []CommandInfo `json:"commands"`
}

type FileEntry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	IsDir      bool      `json:"isDir"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt,omitzero"`
	Kind       string    `json:"kind"`
}

type FilesListRequest struct {
	Path string `json:"path,omitempty"`
}

type FilesListResponse struct {
	Root        string      `json:"root"`
	CurrentPath string      `json:"currentPath"`
	Entries     []FileEntry `json:"entries"`
}

type FilesDownloadRequest struct {
	Path string `json:"path"`
}

// ACPProjectID uses the host's path semantics for workspace identity.
func ACPProjectID(cwd string) string {
	if cwd == "" {
		return ""
	}
	clean := filepath.Clean(cwd)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

const (
	AttachmentImage = "image"
	AttachmentFile  = "file"
)

type AttachmentRef struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	MimeType         string `json:"mimeType"`
	Size             int64  `json:"size"`
	Kind             string `json:"kind"`
	LocalPath        string `json:"localPath,omitempty"`
	DownloadURL      string `json:"downloadUrl,omitempty"`
	CiphertextSHA256 string `json:"ciphertextSha256,omitempty"`
}

type UserMessageData struct {
	Attachments []AttachmentRef `json:"attachments"`
}

type SessionCreate struct {
	Engine         Engine          `json:"engine"`
	Title          string          `json:"title,omitempty"`
	CWD            string          `json:"cwd,omitempty"`
	Model          string          `json:"model,omitempty"`
	ProjectID      string          `json:"projectId,omitempty"`
	EnvironmentID  string          `json:"environmentId,omitempty"`
	Mode           string          `json:"mode,omitempty"`
	Effort         string          `json:"effort,omitempty"`
	ApprovalPolicy ApprovalPolicy  `json:"approvalPolicy,omitempty"`
	Prompt         string          `json:"prompt,omitempty"`
	Attachments    []AttachmentRef `json:"attachments,omitempty"`
}

type SessionUpdate struct {
	Title          *string         `json:"title,omitempty"`
	Model          *string         `json:"model,omitempty"`
	Archived       *bool           `json:"archived,omitempty"`
	Mode           *string         `json:"mode,omitempty"`
	Effort         *string         `json:"effort,omitempty"`
	ApprovalPolicy *ApprovalPolicy `json:"approvalPolicy,omitempty"`
}

type SessionSend struct {
	Text        string          `json:"text"`
	Attachments []AttachmentRef `json:"attachments,omitempty"`
}

type SessionGet struct {
	HistoryLimit int  `json:"historyLimit,omitempty"`
	BeforeIndex  *int `json:"beforeIndex,omitempty"`
}

type SessionDetail struct {
	Session            SessionSummary   `json:"session"`
	History            []TimelineEvent  `json:"history"`
	PendingPermissions *[]TimelineEvent `json:"pendingPermissions,omitempty"`
	HistoryTruncated   bool             `json:"historyTruncated,omitempty"`
	HasMoreHistory     bool             `json:"hasMoreHistory,omitempty"`
	NextBeforeIndex    *int             `json:"nextBeforeIndex,omitempty"`
}

type SessionsList struct {
	Sessions []SessionSummary `json:"sessions"`
	Engines  []EngineStatus   `json:"engines"`
}

type ModelList struct {
	Models []ModelInfo `json:"models"`
}

type WorkspaceList struct {
	Workspaces []WorkspaceInfo `json:"workspaces"`
}

type HostsList struct {
	Hosts []HostInfo `json:"hosts"`
}

type ApprovalPolicySet struct {
	ApprovalPolicy ApprovalPolicy `json:"approvalPolicy"`
}

type PermissionRespond struct {
	PermissionID string              `json:"permissionId"`
	Decision     string              `json:"decision"`
	Answers      []AskQuestionAnswer `json:"answers,omitempty"`
	Reason       string              `json:"reason,omitempty"`
}

type AskQuestionAnswer struct {
	Question          string   `json:"question,omitempty"`
	SelectedOptionIDs []string `json:"selectedOptionIds,omitempty"`
	WriteInResponse   string   `json:"writeInResponse,omitempty"`
	Skipped           bool     `json:"skipped,omitempty"`
}

type PairCreateRequest struct {
	HostID   string `json:"hostId"`
	HostName string `json:"hostName,omitempty"`
}

type PairCreateResponse struct {
	PairCode  string    `json:"pairCode"`
	PairToken string    `json:"pairToken"`
	ExpiresAt time.Time `json:"expiresAt"`
	QR        PairingQR `json:"qr"`
}

type PairClaimRequest struct {
	PairCode   string `json:"pairCode,omitempty"`
	PairToken  string `json:"pairToken,omitempty"`
	DeviceName string `json:"deviceName"`
}

type PairClaimResponse struct {
	DeviceToken string    `json:"deviceToken"`
	DeviceID    string    `json:"deviceId"`
	HostID      string    `json:"hostId"`
	WSURL       string    `json:"wsUrl"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

type DeviceRevokeRequest struct {
	DeviceID string `json:"deviceId"`
}

type PairingQR struct {
	Version   int       `json:"v"`
	RelayURL  string    `json:"relayUrl"`
	PairToken string    `json:"pairToken"`
	HostID    string    `json:"hostId"`
	HostName  string    `json:"hostName,omitempty"`
	TLSPin    string    `json:"tlsPin,omitempty"`
	E2EEKey   string    `json:"e2eeKey,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (qr PairingQR) URI() string {
	query := url.Values{
		"relayUrl":  {qr.RelayURL},
		"pairToken": {qr.PairToken},
		"hostId":    {qr.HostID},
		"expiresAt": {qr.ExpiresAt.UTC().Format(time.RFC3339)},
	}
	if qr.HostName != "" {
		query.Set("hostName", qr.HostName)
	}
	if qr.TLSPin != "" {
		query.Set("tlsPin", qr.TLSPin)
	}
	if qr.E2EEKey != "" {
		query.Set("e2eeKey", qr.E2EEKey)
	}
	return (&url.URL{Scheme: "agy-pair", Host: "v1", RawQuery: query.Encode()}).String()
}

type ReplayRequest struct {
	AfterSeq uint64 `json:"afterSeq"`
}

type ReplayResponse struct {
	Events    []Envelope `json:"events"`
	OldestSeq uint64     `json:"oldestSeq"`
	LatestSeq uint64     `json:"latestSeq"`
	Gap       bool       `json:"gap"`
}
