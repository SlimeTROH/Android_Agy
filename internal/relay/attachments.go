package relay

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/attachment"
	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	attachmentTTL       = 5 * time.Minute
	hostAttachmentTTL   = 10 * time.Minute
	attachmentQuota     = 128 << 20
	attachmentSlots     = 256
	hostAttachmentQuota = 32 << 20
	hostAttachmentSlots = 16
	multipartOverhead   = 64 << 10
)

type attachmentOrigin uint8

const (
	deviceAttachment attachmentOrigin = iota
	hostAttachment
)

var (
	errUploadSize   = errors.New("附件超过 20 MiB 上限")
	errUploadBad    = errors.New("provide one multipart file field or a raw attachment with X-AGY-Filename")
	errUploadType   = errors.New("invalid attachment media type")
	errDownloadBusy = errors.New("attachment download is in progress")
)

type stagedAttachment struct {
	ref       protocol.AttachmentRef
	hostID    string
	origin    attachmentOrigin
	data      []byte
	expiresAt time.Time
	readers   int
}

type attachmentStore struct {
	mu      sync.Mutex
	files   map[string]*stagedAttachment
	used    int64
	uploads int
	stopped bool
	hosts   map[string]attachmentUsage
}

type attachmentUsage struct {
	bytes int64
	slots int
}

func (a *attachmentStore) reserve(hostID string, size int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	host := a.hosts[hostID]
	if a.stopped || len(a.files)+a.uploads >= attachmentSlots || a.used+size > attachmentQuota ||
		host.slots >= hostAttachmentSlots || host.bytes+size > hostAttachmentQuota {
		return false
	}
	if a.hosts == nil {
		a.hosts = make(map[string]attachmentUsage)
	}
	a.hosts[hostID] = attachmentUsage{host.bytes + size, host.slots + 1}
	a.uploads++
	a.used += size
	return true
}

func (a *attachmentStore) release(hostID string, size int64, file *stagedAttachment) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.uploads--
	a.used -= size
	if file == nil || a.stopped {
		a.dropUsage(hostID, size)
		return false
	}
	if a.files == nil {
		a.files = make(map[string]*stagedAttachment)
	}
	a.files[file.ref.ID] = file
	a.used += file.ref.Size
	host := a.hosts[hostID]
	host.bytes += file.ref.Size - size
	a.hosts[hostID] = host
	return true
}

func (a *attachmentStore) dropUsage(hostID string, size int64) {
	host := a.hosts[hostID]
	host.bytes -= size
	host.slots--
	if host.slots == 0 {
		delete(a.hosts, hostID)
	} else {
		a.hosts[hostID] = host
	}
}

func (a *attachmentStore) checkout(id, hostID string, origin attachmentOrigin, now time.Time) (*stagedAttachment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	file := a.files[id]
	if file == nil || file.hostID != hostID || file.origin != origin || !now.Before(file.expiresAt) {
		return nil, nil
	}
	if origin == deviceAttachment && file.readers > 0 {
		return nil, errDownloadBusy
	}
	file.readers++
	return file, nil
}

func (a *attachmentStore) complete(file *stagedAttachment, sent bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.files[file.ref.ID] != file {
		return
	}
	file.readers--
	if file.readers == 0 && (file.origin == deviceAttachment && sent || !time.Now().Before(file.expiresAt)) {
		a.remove(file)
	}
}

func (a *attachmentStore) remove(file *stagedAttachment) {
	delete(a.files, file.ref.ID)
	a.used -= file.ref.Size
	a.dropUsage(file.hostID, file.ref.Size)
}

func (a *attachmentStore) expire(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, file := range a.files {
		if file.readers == 0 && !now.Before(file.expiresAt) {
			a.remove(file)
		}
	}
}

func (a *attachmentStore) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	for _, file := range a.files {
		a.remove(file)
	}
}

func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	device, err := s.config.Store.AuthenticateDevice(bearerToken(r))
	if err != nil {
		writeError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "invalid device token")
		return
	}
	s.stageAttachment(w, r, device.HostID, deviceAttachment, attachmentTTL)
}

func (s *Server) uploadHostAttachment(w http.ResponseWriter, r *http.Request) {
	host, err := s.attachmentHost(r)
	if err != nil {
		writeHostAuthError(w, err)
		return
	}
	s.stageAttachment(w, r, host.ID, hostAttachment, hostAttachmentTTL)
}

func (s *Server) stageAttachment(w http.ResponseWriter, r *http.Request, hostID string, origin attachmentOrigin, ttl time.Duration) {
	partLimit := int64(protocol.MaxAttachmentBytes)
	contentType := r.Header.Get("Content-Type")
	encrypted := contentType == protocol.EncryptedAttachmentMIME && r.Header.Get("X-AGY-Filename") == protocol.EncryptedAttachmentName
	if s.config.OpenEnrollment && !encrypted {
		writeError(w, http.StatusForbidden, protocol.CodeForbidden, "end-to-end encryption is required")
		return
	}
	if encrypted {
		partLimit = protocol.MaxEncryptedAttachmentBytes
	}
	limit := partLimit
	var boundary string
	if contentType != "" {
		mediaType, params, err := mime.ParseMediaType(contentType)
		if err != nil {
			writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, errUploadType.Error())
			return
		}
		if mediaType == "multipart/form-data" {
			boundary = params["boundary"]
			if boundary == "" {
				writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, errUploadBad.Error())
				return
			}
			limit += multipartOverhead
		}
	}
	if r.ContentLength > limit {
		writeError(w, http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, errUploadSize.Error())
		return
	}
	reserve := partLimit
	if r.ContentLength >= 0 {
		reserve = min(reserve, r.ContentLength)
	}
	if !s.attachments.reserve(hostID, reserve) {
		writeError(w, http.StatusServiceUnavailable, protocol.CodeBusy, "relay attachment storage is full, retry shortly")
		return
	}
	reserved := true
	defer func() {
		if reserved {
			s.attachments.release(hostID, reserve, nil)
		}
	}()
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(2 * time.Minute)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)
	body := http.MaxBytesReader(w, r.Body, limit)
	defer body.Close()
	name, mediaType, data, err := readAttachmentUpload(r, body, boundary, partLimit)
	if err != nil {
		var maxSize *http.MaxBytesError
		if errors.Is(err, errUploadSize) || errors.As(err, &maxSize) {
			writeError(w, http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, errUploadSize.Error())
			return
		}
		message := errUploadBad.Error()
		if errors.Is(err, errUploadType) {
			message = errUploadType.Error()
		}
		writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, message)
		return
	}
	id, err := auth.NewSecret()
	if err != nil {
		writeInternalError(w, "generate attachment ID", err)
		return
	}
	if encrypted {
		if len(data) < 33 || !bytes.HasPrefix(data, []byte("AGYE\x01")) {
			writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, "invalid encrypted attachment")
			return
		}
		mediaType = protocol.EncryptedAttachmentMIME
	} else if mediaType == "" || mediaType == "application/octet-stream" {
		mediaType = strings.SplitN(http.DetectContentType(data), ";", 2)[0]
	}
	kind := protocol.AttachmentFile
	if strings.HasPrefix(mediaType, "image/") {
		kind = protocol.AttachmentImage
	}
	ref := protocol.AttachmentRef{ID: id, Name: attachment.Filename(name), MimeType: mediaType, Kind: kind, Size: int64(len(data))}
	file := &stagedAttachment{ref: ref, hostID: hostID, origin: origin, data: data, expiresAt: time.Now().Add(ttl)}
	reserved = false
	if !s.attachments.release(hostID, reserve, file) {
		writeError(w, http.StatusServiceUnavailable, protocol.CodeUnavailable, "relay is shutting down")
		return
	}
	writeJSON(w, http.StatusOK, ref)
}

func readAttachmentUpload(r *http.Request, body io.Reader, boundary string, limit int64) (name, mediaType string, data []byte, err error) {
	if boundary == "" {
		name = r.Header.Get("X-AGY-Filename")
		if strings.TrimSpace(name) == "" {
			return "", "", nil, errUploadBad
		}
		mediaType = r.Header.Get("X-AGY-Mime")
		if mediaType == "" {
			mediaType = r.Header.Get("Content-Type")
		}
		data, err = readAttachmentPart(body, limit)
	} else {
		reader := multipart.NewReader(body, boundary)
		for {
			part, nextErr := reader.NextPart()
			if nextErr == io.EOF {
				break
			}
			if nextErr != nil {
				return "", "", nil, nextErr
			}
			if part.FormName() != "file" {
				if _, err = io.Copy(io.Discard, part); err != nil {
					return "", "", nil, err
				}
				continue
			}
			if name != "" || part.FileName() == "" {
				return "", "", nil, errUploadBad
			}
			name, mediaType = part.FileName(), part.Header.Get("Content-Type")
			data, err = readAttachmentPart(part, limit)
			if err != nil {
				return "", "", nil, err
			}
		}
	}
	if err != nil {
		return "", "", nil, err
	}
	if strings.TrimSpace(name) == "" {
		return "", "", nil, errUploadBad
	}
	if mediaType != "" {
		mediaType, _, err = mime.ParseMediaType(mediaType)
		if err != nil {
			return "", "", nil, errUploadType
		}
	}
	return name, mediaType, data, nil
}

func readAttachmentPart(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if int64(len(data)) > limit {
		return nil, errUploadSize
	}
	return data, err
}

func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	if !attachmentGet(w, r) {
		return
	}
	host, err := s.attachmentHost(r)
	if err != nil {
		writeHostAuthError(w, err)
		return
	}
	s.serveAttachment(w, r, host.ID, deviceAttachment)
}

func (s *Server) downloadClientAttachment(w http.ResponseWriter, r *http.Request) {
	if !attachmentGet(w, r) {
		return
	}
	device, err := s.config.Store.AuthenticateDevice(bearerToken(r))
	if err != nil {
		writeError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "invalid device token")
		return
	}
	s.serveAttachment(w, r, device.HostID, hostAttachment)
}

func attachmentGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet {
		return true
	}
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, protocol.CodeBadRequest, "attachments must be downloaded using GET")
	return false
}

func (s *Server) attachmentHost(r *http.Request) (auth.Host, error) {
	hostID, token := r.Header.Get(protocol.HeaderHostID), bearerToken(r)
	if hostID == "" || token == "" {
		return auth.Host{}, auth.ErrUnauthorized
	}
	return s.config.Store.AuthenticateHost(hostID, "", token, false)
}

func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request, hostID string, origin attachmentOrigin) {
	file, err := s.attachments.checkout(r.PathValue("id"), hostID, origin, time.Now())
	if err != nil {
		writeError(w, http.StatusConflict, protocol.CodeConflict, err.Error())
		return
	}
	if file == nil {
		writeError(w, http.StatusNotFound, protocol.CodeNotFound, "attachment is unavailable or expired")
		return
	}
	sent := false
	defer func() { s.attachments.complete(file, sent) }()
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", file.ref.MimeType)
	w.Header().Set("Content-Length", strconv.FormatInt(file.ref.Size, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.ref.Name}))
	w.WriteHeader(http.StatusOK)
	written, copyErr := io.Copy(w, bytes.NewReader(file.data))
	flushErr := controller.Flush()
	sent = copyErr == nil && (flushErr == nil || errors.Is(flushErr, http.ErrNotSupported)) &&
		written == file.ref.Size && r.Context().Err() == nil
}
