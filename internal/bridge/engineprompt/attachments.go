// Package engineprompt preserves Bridge attachment metadata in native engine history.
package engineprompt

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/androidagy/androidagy/internal/attachment"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const attachmentMarker = "AndroidAgy attachments (saved on this PC):\n"
const attachmentSeparator = "\n\n"
const desktopAttachmentPrefix = "[附件: "

// WithAttachments appends the local context that either engine can inspect.
func WithAttachments(text string, attachments []protocol.AttachmentRef) string {
	if len(attachments) == 0 {
		return text
	}
	if text != "" {
		text += attachmentSeparator
	}
	return text + attachmentMarker + string(protocol.JSON(protocol.UserMessageData{Attachments: attachments}))
}

// WithDesktopFileAttachments passes local paths as readable lines in Desktop.
func WithDesktopFileAttachments(text string, attachments []protocol.AttachmentRef) string {
	if len(attachments) == 0 {
		return text
	}
	var prompt strings.Builder
	if text != "" {
		prompt.WriteString(text)
		prompt.WriteString(attachmentSeparator)
	}
	for i, ref := range attachments {
		if i != 0 {
			prompt.WriteByte('\n')
		}
		name := strings.ReplaceAll(attachment.Filename(ref.Name), "]", "］")
		fmt.Fprintf(&prompt, "%s%s] %s", desktopAttachmentPrefix, name, ref.LocalPath)
	}
	return prompt.String()
}

// RestoreAttachments reads presentation metadata from native conversation history.
// Paths found in a history record are only shown in the client.
func RestoreAttachments(event protocol.TimelineEvent) protocol.TimelineEvent {
	if event.Type != protocol.EventUserMessage {
		return event
	}
	if event.Engine == protocol.EngineDesktop {
		if restored, ok := restoreDesktopFileAttachments(event); ok {
			return restored
		}
	}
	text := event.Text
	index := strings.LastIndex(text, attachmentMarker)
	if index < 0 {
		return event
	}
	var prefix, suffix string
	const openRequest, closeRequest = "<USER_REQUEST>", "</USER_REQUEST>"
	if start, end := strings.Index(text, openRequest), strings.LastIndex(text, closeRequest); start >= 0 && index >= start+len(openRequest) && index < end {
		start += len(openRequest)
		prefix, text, suffix = text[:start], text[start:end], text[end:]
		index -= start
	}
	message := text[:index]
	if index != 0 {
		if body, separated := strings.CutSuffix(message, attachmentSeparator); separated {
			message = body
		} else if prefix != "" && strings.TrimSpace(message) == "" {
			message = ""
		} else {
			return event
		}
	}
	var data protocol.UserMessageData
	if err := json.Unmarshal([]byte(text[index+len(attachmentMarker):]), &data); err != nil || len(data.Attachments) == 0 {
		return event
	}
	for _, attachment := range data.Attachments {
		if attachment.ID == "" || attachment.Name == "" || attachment.Size < 0 || attachment.Size > protocol.MaxAttachmentBytes ||
			(attachment.Kind != protocol.AttachmentImage && attachment.Kind != protocol.AttachmentFile) {
			return event
		}
	}
	event.Text = prefix + message + suffix
	event.Data = protocol.JSON(data)
	return event
}

func restoreDesktopFileAttachments(event protocol.TimelineEvent) (protocol.TimelineEvent, bool) {
	text := event.Text
	var prefix, suffix string
	const openRequest, closeRequest = "<USER_REQUEST>", "</USER_REQUEST>"
	if start, end := strings.Index(text, openRequest), strings.LastIndex(text, closeRequest); start >= 0 && end >= start+len(openRequest) {
		start += len(openRequest)
		prefix, text, suffix = text[:start], text[start:end], text[end:]
	}
	lines := strings.Split(strings.TrimRightFunc(text, unicode.IsSpace), "\n")
	start := len(lines)
	var data protocol.UserMessageData
	for start > 0 {
		line := strings.TrimSuffix(lines[start-1], "\r")
		body, ok := strings.CutPrefix(line, desktopAttachmentPrefix)
		name, localPath, separated := strings.Cut(body, "] ")
		if !ok || !separated || name == "" || !filepath.IsAbs(localPath) {
			break
		}
		mediaType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
		kind := protocol.AttachmentFile
		if strings.HasPrefix(mediaType, "image/") {
			kind = protocol.AttachmentImage
		}
		data.Attachments = append(data.Attachments, protocol.AttachmentRef{
			ID:   fmt.Sprintf("desktop-file-%x", sha256.Sum256([]byte(localPath))),
			Name: name, MimeType: mediaType, Kind: kind, LocalPath: localPath,
		})
		start--
	}
	if len(data.Attachments) == 0 || (start > 0 && strings.TrimSpace(lines[start-1]) != "") {
		return event, false
	}
	slices.Reverse(data.Attachments)
	event.Text = prefix + strings.TrimRightFunc(strings.Join(lines[:start], "\n"), unicode.IsSpace) + suffix
	event.Data = protocol.JSON(data)
	return event, true
}

const MaxInlineImageBytes = 8 << 20

// InlineImage reads image bytes only from the Bridge's newly staged attachments.
func InlineImage(attachment protocol.AttachmentRef, byteBudget int64) ([]byte, error) {
	if attachment.Kind != protocol.AttachmentImage || attachment.Size <= 0 || attachment.Size > byteBudget {
		return nil, nil
	}
	file, err := os.Open(attachment.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("open staged image: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != attachment.Size {
		return nil, fmt.Errorf("staged image %q changed before sending", attachment.Name)
	}
	bytes, err := io.ReadAll(io.LimitReader(file, attachment.Size+1))
	if err != nil {
		return nil, fmt.Errorf("read staged image: %w", err)
	}
	if int64(len(bytes)) != attachment.Size {
		return nil, fmt.Errorf("staged image %q changed before sending", attachment.Name)
	}
	return bytes, nil
}
