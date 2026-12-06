package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/androidagy/androidagy/internal/attachment"
	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type attachmentDownloader struct {
	origin      string
	host        identity
	key         []byte
	stateDir    string
	desktopHome string
	client      *http.Client
}

func newAttachmentDownloader(origin string, host identity, stateDir string) *attachmentDownloader {
	return &attachmentDownloader{
		origin: origin, host: host, stateDir: stateDir,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
}

func validateAttachmentIDs(refs []protocol.AttachmentRef) error {
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if !portableID(ref.ID) {
			return failure(protocol.CodeBadRequest, "invalid attachment ID")
		}
		if seen[ref.ID] {
			return failure(protocol.CodeBadRequest, "duplicate attachment ID")
		}
		seen[ref.ID] = true
	}
	return nil
}

func portableID(id string) bool {
	return id != "" && len(id) <= 128 && strings.IndexFunc(id, func(char rune) bool {
		return !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_')
	}) < 0
}

func sessionDirectoryName(id string) string {
	if portableID(id) && attachment.Filename(id) == id {
		return id
	}
	return fmt.Sprintf("session-%x", sha256.Sum256([]byte(id)))
}

func (d *attachmentDownloader) save(ctx context.Context, summary protocol.SessionSummary, refs []protocol.AttachmentRef) ([]protocol.AttachmentRef, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	directory, err := d.directory(summary)
	if err != nil {
		return nil, fmt.Errorf("open attachment directory: %w", err)
	}
	defer directory.Close()
	saved := make([]protocol.AttachmentRef, 0, len(refs))
	for _, ref := range refs {
		result, err := d.download(ctx, directory, ref)
		if err != nil {
			for _, old := range saved {
				if cleanupErr := directory.Remove(filepath.Base(old.LocalPath)); cleanupErr != nil {
					err = errors.Join(err, fmt.Errorf("discard unsubmitted attachment %q: %w", old.Name, cleanupErr))
				}
			}
			return nil, err
		}
		saved = append(saved, result)
	}
	return saved, nil
}

func (d *attachmentDownloader) directory(summary protocol.SessionSummary) (*os.Root, error) {
	name := sessionDirectoryName(summary.ID)
	if summary.Engine == protocol.EngineDesktop && summary.CWD == "" && name == summary.ID {
		if root, err := d.desktopUploadDirectory(name); err == nil {
			return root, nil
		}
	}
	if filepath.IsAbs(summary.CWD) {
		if root, err := openUploadDirectory(summary.CWD, ".androidagy-uploads", name); err == nil {
			return root, nil
		}
	}
	return openUploadDirectory(d.stateDir, "uploads", name)
}

func (d *attachmentDownloader) desktopUploadDirectory(session string) (*os.Root, error) {
	home := d.desktopHome
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	profile, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, err
	}
	defer profile.Close()
	conversation, err := openFileDirectory(profile, filepath.Join(".gemini", "antigravity", "brain", session))
	if err != nil {
		return nil, err
	}
	defer conversation.Close()
	uploads, err := makeUploadDirectory(conversation, ".user_uploaded")
	if err != nil {
		return nil, err
	}
	if err := checkUploadDirectoryWritable(uploads); err != nil {
		_ = uploads.Close()
		return nil, err
	}
	return uploads, nil
}

func openUploadDirectory(base, branch, session string) (*os.Root, error) {
	absolute, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	branchRoot, err := makeUploadDirectory(root, branch)
	if err != nil {
		return nil, err
	}
	defer branchRoot.Close()
	directory, err := makeUploadDirectory(branchRoot, session)
	if err != nil {
		return nil, err
	}
	if err := checkUploadDirectoryWritable(directory); err != nil {
		_ = directory.Close()
		return nil, err
	}
	return directory, nil
}

func makeUploadDirectory(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("attachment path component must be a directory")
	}
	return parent.OpenRoot(name)
}

// Check before making a one-time GET, including for directories that already exist.
func checkUploadDirectoryWritable(directory *os.Root) error {
	name := ".upload-check-" + rand.Text()
	file, err := directory.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return errors.Join(file.Close(), directory.Remove(name))
}

func (d *attachmentDownloader) download(ctx context.Context, directory *os.Root, metadata protocol.AttachmentRef) (protocol.AttachmentRef, error) {
	var ref protocol.AttachmentRef
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, d.origin+"/api/v1/attachments/"+metadata.ID, nil)
	if err != nil {
		return ref, err
	}
	request.Header.Set("Authorization", "Bearer "+d.host.Secret)
	request.Header.Set(protocol.HeaderHostID, d.host.ID)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := d.client.Do(request)
	if err != nil {
		return ref, fmt.Errorf("download attachment: %w", err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ref, failure(protocol.CodeNotFound, "attachment is unavailable or expired, upload it again")
	case http.StatusConflict:
		return ref, failure(protocol.CodeConflict, "attachment is already being downloaded")
	default:
		return ref, failure(protocol.CodeUnavailable, fmt.Sprintf("relay returned HTTP %d for the attachment", response.StatusCode))
	}
	if len(d.key) != 0 {
		return d.saveEncryptedAttachment(directory, metadata, response.Body)
	}
	if response.ContentLength < 0 {
		return ref, failure(protocol.CodeUnavailable, "relay did not provide the attachment size")
	}
	if response.ContentLength > protocol.MaxAttachmentBytes {
		return ref, failure(protocol.CodePayloadTooLarge, "附件超过 20 MiB 上限")
	}
	disposition, params, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] == "" {
		return ref, failure(protocol.CodeUnavailable, "relay did not provide the attachment filename")
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return ref, failure(protocol.CodeUnavailable, "relay did not provide the attachment media type")
	}
	name := attachment.Filename(params["filename"])
	kind := protocol.AttachmentFile
	if strings.HasPrefix(mediaType, "image/") {
		kind = protocol.AttachmentImage
	}
	filename, err := writeAttachment(directory, name, response.Body, response.ContentLength)
	if err != nil {
		return ref, fmt.Errorf("save attachment %q: %w", name, err)
	}
	return protocol.AttachmentRef{
		ID: metadata.ID, Name: name, MimeType: mediaType, Kind: kind, Size: response.ContentLength,
		LocalPath: filepath.Join(directory.Name(), filename),
	}, nil
}

func (d *attachmentDownloader) saveEncryptedAttachment(directory *os.Root, ref protocol.AttachmentRef, body io.Reader) (protocol.AttachmentRef, error) {
	if ref.Name == "" || ref.Size < 0 || ref.Size > protocol.MaxAttachmentBytes || ref.CiphertextSHA256 == "" {
		return protocol.AttachmentRef{}, failure(protocol.CodeBadRequest, "invalid encrypted attachment reference")
	}
	data, err := io.ReadAll(io.LimitReader(body, protocol.MaxEncryptedAttachmentBytes+1))
	if err != nil {
		return protocol.AttachmentRef{}, err
	}
	if len(data) > protocol.MaxEncryptedAttachmentBytes || e2ee.BlobDigest(data) != ref.CiphertextSHA256 {
		return protocol.AttachmentRef{}, failure(protocol.CodeForbidden, "encrypted attachment did not match its reference")
	}
	plain, err := e2ee.OpenBlob(d.key, d.host.ID, e2ee.ClientToHost, data)
	if err != nil || int64(len(plain)) != ref.Size {
		return protocol.AttachmentRef{}, failure(protocol.CodeForbidden, "encrypted attachment authentication failed")
	}
	ref.Name = attachment.Filename(ref.Name)
	ref.MimeType, _, err = mime.ParseMediaType(ref.MimeType)
	if err != nil {
		return protocol.AttachmentRef{}, failure(protocol.CodeBadRequest, "invalid encrypted attachment media type")
	}
	ref.Kind = protocol.AttachmentFile
	if strings.HasPrefix(ref.MimeType, "image/") {
		ref.Kind = protocol.AttachmentImage
	}
	filename, err := writeAttachment(directory, ref.Name, bytes.NewReader(plain), ref.Size)
	if err != nil {
		return protocol.AttachmentRef{}, err
	}
	ref.LocalPath = filepath.Join(directory.Name(), filename)
	ref.DownloadURL, ref.CiphertextSHA256 = "", ""
	return ref, nil
}

func writeAttachment(directory *os.Root, name string, body io.Reader, size int64) (string, error) {
	stamp := time.Now().UTC()
	var filename string
	var file *os.File
	for offset := range 16 {
		filename = stamp.Add(time.Duration(offset)).Format("20060102T150405.000000000Z") + "-" + name
		var err error
		file, err = directory.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if !errors.Is(err, os.ErrExist) {
			if err != nil {
				return "", err
			}
			break
		}
	}
	if file == nil {
		return "", errors.New("could not allocate a unique attachment filename")
	}
	written, writeErr := io.Copy(file, io.LimitReader(body, size+1))
	closeErr := file.Close()
	if writeErr == nil && written != size {
		writeErr = errors.New("download size differs from relay metadata")
	}
	if err := errors.Join(writeErr, closeErr); err != nil {
		return "", errors.Join(err, directory.Remove(filename))
	}
	return filename, nil
}
