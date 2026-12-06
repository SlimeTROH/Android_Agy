package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/androidagy/androidagy/internal/attachment"
	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type fileBoundary struct {
	anchor string
	path   string
}

func (d *daemon) fileSession(ctx context.Context, id string) (protocol.SessionSummary, error) {
	if id == "" {
		return protocol.SessionSummary{}, failure(protocol.CodeBadRequest, "sessionId is required")
	}
	current, err := d.lookupSession(ctx, id)
	if err != nil {
		return protocol.SessionSummary{}, err
	}
	return d.mergeSession(current.desktop, current.acp), nil
}

// A remote ACP session can specify a CWD, so only locally configured workspaces
// can authorize a workspace file read. Desktop supplies its CWD from its project.
func (d *daemon) workspaceBoundary(summary protocol.SessionSummary) fileBoundary {
	if summary.Engine == protocol.EngineDesktop && filepath.IsAbs(summary.ProjectPath) {
		if _, ok := pathWithin(summary.ProjectPath, summary.CWD); ok {
			return fileBoundary{anchor: summary.ProjectPath, path: summary.CWD}
		}
		return fileBoundary{anchor: summary.ProjectPath, path: summary.ProjectPath}
	}
	return d.configuredWorkspace(summary.CWD)
}

func (d *daemon) configuredWorkspace(path string) fileBoundary {
	if filepath.IsAbs(path) {
		for _, workspace := range d.workspaces {
			if _, ok := pathWithin(workspace.Path, path); ok {
				return fileBoundary{anchor: workspace.Path, path: path}
			}
		}
	}
	return fileBoundary{}
}

func pathWithin(root, path string) (string, bool) {
	if root == "" || !filepath.IsAbs(path) {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return rel, true
}

func (boundary fileBoundary) open() (*os.Root, error) {
	rel, ok := pathWithin(boundary.anchor, boundary.path)
	if !ok {
		return nil, failure(protocol.CodeForbidden, "session has no approved workspace directory")
	}
	root, err := os.OpenRoot(boundary.anchor)
	if err != nil || rel == "." {
		return root, err
	}
	defer root.Close()
	return openFileDirectory(root, rel)
}

// Reject symbolic links at each path component. os.Root also enforces
// containment if a directory entry changes between inspection and opening.
func inspectFilePath(root *os.Root, relative string) (fs.FileInfo, error) {
	part := "."
	var info fs.FileInfo
	for _, name := range strings.Split(filepath.ToSlash(relative), "/") {
		part = filepath.Join(part, name)
		var err error
		info, err = root.Lstat(part)
		if err != nil {
			return nil, err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil, failure(protocol.CodeForbidden, "symbolic links and junctions are not workspace file entries")
		}
	}
	return info, nil
}

func openFileDirectory(root *os.Root, relative string) (*os.Root, error) {
	info, err := inspectFilePath(root, relative)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, failure(protocol.CodeBadRequest, "path is not a directory")
	}
	return root.OpenRoot(relative)
}

func workspaceRelative(path string) (string, error) {
	if path == "" {
		path = "."
	}
	relative, err := filepath.Localize(filepath.ToSlash(path))
	if err != nil {
		return "", failure(protocol.CodeForbidden, "path must be relative to the workspace and contain no traversal")
	}
	return relative, nil
}

func downloadPath(path string) (string, error) {
	if strings.HasPrefix(strings.ToLower(path), "file:") {
		parsed, err := url.Parse(path)
		if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
			(parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost")) || !strings.HasPrefix(parsed.Path, "/") {
			return "", failure(protocol.CodeBadRequest, "invalid local file URL")
		}
		path = parsed.Path
		if runtime.GOOS == "windows" && len(path) > 2 && path[2] == ':' {
			path = path[1:]
		}
	}
	if path == "" {
		return "", failure(protocol.CodeBadRequest, "file path is required")
	}
	for _, component := range strings.Split(filepath.ToSlash(path), "/") {
		if component == ".." {
			return "", failure(protocol.CodeForbidden, "file path contains traversal")
		}
	}
	return filepath.FromSlash(path), nil
}

func (d *daemon) workspaceStatePath(boundary fileBoundary) string {
	state, err := filepath.Abs(d.attachments.stateDir)
	if err != nil {
		return ""
	}
	// The configured workspace root itself can be an operator-chosen alias.
	physicalState, stateErr := filepath.EvalSymlinks(state)
	physicalAnchor, anchorErr := filepath.EvalSymlinks(boundary.anchor)
	if stateErr == nil && anchorErr == nil {
		if rel, err := filepath.Rel(physicalAnchor, physicalState); err == nil {
			return filepath.Join(boundary.anchor, rel)
		}
	}
	return state
}

func privateWorkspacePath(state, path string) bool {
	if _, inside := pathWithin(state, path); inside {
		return true
	}
	for _, component := range strings.Split(filepath.ToSlash(path), "/") {
		if runtime.GOOS == "windows" {
			component = strings.ToLower(strings.TrimRight(component, " ."))
		}
		// Keep the VPS enrollment configuration private even when it sits
		// beside the active bridge state directory in the workspace.
		if component == ".androidagy" {
			return true
		}
	}
	return false
}

func (d *daemon) filesCommand(ctx context.Context, request protocol.Envelope) (any, error) {
	summary, err := d.fileSession(ctx, request.SessionID)
	if err != nil {
		return nil, err
	}
	switch request.Method {
	case protocol.MethodFilesList:
		var input protocol.FilesListRequest
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		return d.listFiles(summary, input.Path)
	default:
		var input protocol.FilesDownloadRequest
		if err := payload(request, &input); err != nil {
			return nil, err
		}
		return d.downloadFile(ctx, summary, input.Path)
	}
}

func fileError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return failure(protocol.CodeNotFound, "file or directory not found")
	}
	if errors.Is(err, fs.ErrPermission) {
		return failure(protocol.CodeForbidden, "file or directory is not readable")
	}
	return err
}

func (d *daemon) listFiles(summary protocol.SessionSummary, path string) (protocol.FilesListResponse, error) {
	var result protocol.FilesListResponse
	relative, err := workspaceRelative(path)
	if err != nil {
		return result, err
	}
	boundary := d.workspaceBoundary(summary)
	absolute := filepath.Join(boundary.path, relative)
	state := d.workspaceStatePath(boundary)
	if privateWorkspacePath(state, absolute) {
		return result, failure(protocol.CodeForbidden, "bridge state is outside workspace file access")
	}
	root, err := boundary.open()
	if err != nil {
		return result, fileError(err)
	}
	defer root.Close()
	directory, err := openFileDirectory(root, relative)
	if err != nil {
		return result, fileError(err)
	}
	defer directory.Close()
	entries, err := fs.ReadDir(directory.FS(), ".")
	if err != nil {
		return result, fileError(err)
	}
	result = protocol.FilesListResponse{Root: boundary.path, Entries: make([]protocol.FileEntry, 0, len(entries))}
	if relative != "." {
		result.CurrentPath = filepath.ToSlash(relative)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || privateWorkspacePath(state, filepath.Join(absolute, entry.Name())) {
			continue
		}
		info, err := entry.Info()
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			continue
		}
		kind := protocol.AttachmentFile
		if info.IsDir() {
			kind = "directory"
		} else if strings.HasPrefix(mime.TypeByExtension(filepath.Ext(entry.Name())), "image/") {
			kind = protocol.AttachmentImage
		}
		result.Entries = append(result.Entries, protocol.FileEntry{
			Name: entry.Name(), Path: filepath.ToSlash(filepath.Join(relative, entry.Name())),
			IsDir: info.IsDir(), Size: info.Size(), ModifiedAt: info.ModTime(), Kind: kind,
		})
	}
	sort.SliceStable(result.Entries, func(i, j int) bool {
		return result.Entries[i].IsDir && !result.Entries[j].IsDir
	})
	return result, nil
}

func (d *daemon) downloadBoundary(summary protocol.SessionSummary, path string) (fileBoundary, string, error) {
	workspace := d.workspaceBoundary(summary)
	if !filepath.IsAbs(path) {
		rel, err := workspaceRelative(path)
		if err != nil {
			return fileBoundary{}, "", err
		}
		if workspace.path != "" && !privateWorkspacePath(d.workspaceStatePath(workspace), filepath.Join(workspace.path, rel)) {
			return workspace, rel, nil
		}
	} else {
		state, err := filepath.Abs(d.attachments.stateDir)
		if err != nil {
			return fileBoundary{}, "", err
		}
		root := fileBoundary{anchor: state, path: filepath.Join(state, "uploads", sessionDirectoryName(summary.ID))}
		if rel, ok := pathWithin(root.path, path); ok {
			return root, rel, nil
		}
		if portableID(summary.ID) {
			home := d.desktopHome
			if home == "" {
				home, _ = os.UserHomeDir()
			}
			root = fileBoundary{anchor: home, path: filepath.Join(home, ".gemini", "antigravity", "brain", summary.ID)}
			if rel, ok := pathWithin(root.path, path); ok {
				return root, rel, nil
			}
		}
		if rel, ok := pathWithin(workspace.path, path); ok && !privateWorkspacePath(d.workspaceStatePath(workspace), path) {
			return workspace, rel, nil
		}
	}
	return fileBoundary{}, "", failure(protocol.CodeForbidden, "file is outside the approved workspace or session artifact directories")
}

func (d *daemon) downloadFile(ctx context.Context, summary protocol.SessionSummary, raw string) (protocol.AttachmentRef, error) {
	var result protocol.AttachmentRef
	path, err := downloadPath(raw)
	if err != nil {
		return result, err
	}
	boundary, relative, err := d.downloadBoundary(summary, path)
	if err != nil {
		return result, err
	}
	relative, err = workspaceRelative(relative)
	if err != nil {
		return result, err
	}
	root, err := boundary.open()
	if err != nil {
		return result, fileError(err)
	}
	defer root.Close()
	info, err := inspectFilePath(root, relative)
	if err != nil {
		return result, fileError(err)
	}
	if !info.Mode().IsRegular() {
		return result, failure(protocol.CodeBadRequest, "path is not a regular file")
	}
	file, err := root.Open(relative)
	if err != nil {
		return result, fileError(err)
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return result, fileError(err)
	}
	if !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return result, failure(protocol.CodeForbidden, "file changed before opening")
	}
	if actual.Size() > protocol.MaxAttachmentBytes {
		return result, failure(protocol.CodePayloadTooLarge, "附件超过 20 MiB 上限")
	}
	return d.attachments.uploadForClient(ctx, file, actual)
}

func (d *attachmentDownloader) uploadForClient(ctx context.Context, file *os.File, info fs.FileInfo) (protocol.AttachmentRef, error) {
	var ref protocol.AttachmentRef
	mediaType := mime.TypeByExtension(filepath.Ext(info.Name()))
	if mediaType == "" {
		var header [512]byte
		n, err := file.ReadAt(header[:], 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return ref, err
		}
		mediaType = http.DetectContentType(header[:n])
	}
	name := attachment.Filename(info.Name())
	wireName, wireMIME, wireSize := name, mediaType, info.Size()
	body := io.LimitReader(file, info.Size())
	var digest string
	if len(d.key) != 0 {
		plain, err := io.ReadAll(body)
		if err != nil {
			return ref, err
		}
		if int64(len(plain)) != info.Size() {
			return ref, failure(protocol.CodeConflict, "file changed while reading")
		}
		sealed, err := e2ee.SealBlob(d.key, d.host.ID, e2ee.HostToClient, plain)
		if err != nil {
			return ref, err
		}
		wireName, wireMIME, wireSize = protocol.EncryptedAttachmentName, protocol.EncryptedAttachmentMIME, int64(len(sealed))
		digest, body = e2ee.BlobDigest(sealed), bytes.NewReader(sealed)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, d.origin+"/api/v1/host/attachments", body)
	if err != nil {
		return ref, err
	}
	request.ContentLength = wireSize
	request.Header.Set("Authorization", "Bearer "+d.host.Secret)
	request.Header.Set(protocol.HeaderHostID, d.host.ID)
	request.Header.Set("Content-Type", wireMIME)
	request.Header.Set("X-AGY-Mime", wireMIME)
	request.Header.Set("X-AGY-Filename", wireName)
	response, err := d.client.Do(request)
	if err != nil {
		return ref, err
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(response.Body, 16<<10))
	if response.StatusCode != http.StatusOK {
		var body struct {
			Error protocol.WireError `json:"error"`
		}
		if decoder.Decode(&body) == nil && body.Error.Code != "" {
			return ref, failure(body.Error.Code, body.Error.Message)
		}
		return ref, failure(protocol.CodeUnavailable, "relay rejected the file upload")
	}
	if err := decoder.Decode(&ref); err != nil || !portableID(ref.ID) || ref.Size != wireSize {
		return protocol.AttachmentRef{}, failure(protocol.CodeUnavailable, "relay returned an invalid file reference")
	}
	if digest != "" {
		kind := protocol.AttachmentFile
		if strings.HasPrefix(mediaType, "image/") {
			kind = protocol.AttachmentImage
		}
		return protocol.AttachmentRef{ID: ref.ID, Name: name, MimeType: mediaType, Size: info.Size(), Kind: kind, CiphertextSHA256: digest}, nil
	}
	ref.LocalPath = ""
	return ref, nil
}
