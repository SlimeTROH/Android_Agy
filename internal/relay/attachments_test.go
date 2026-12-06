package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestFullSizeEncryptedBlobAndPerHostSlots(t *testing.T) {
	server := startTestServer(t)
	claim := pairPhone(t, server)
	request := attachmentRequester(t, server)
	blob, err := e2ee.SealBlob(make([]byte, 32), testHostID, e2ee.ClientToHost, make([]byte, protocol.MaxAttachmentBytes))
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": protocol.EncryptedAttachmentMIME, "X-AGY-Filename": protocol.EncryptedAttachmentName}
	_, result := request(http.MethodPost, "/api/v1/attachments", claim.DeviceToken, "", bytes.NewReader(blob), headers, http.StatusOK)
	var ref protocol.AttachmentRef
	if json.Unmarshal(result, &ref) != nil || ref.Name != protocol.EncryptedAttachmentName ||
		ref.MimeType != protocol.EncryptedAttachmentMIME || ref.Size != int64(len(blob)) {
		t.Fatal("Relay did not preserve opaque blob metadata")
	}
	request(http.MethodPost, "/api/v1/attachments", claim.DeviceToken, "", bytes.NewReader(blob), headers, http.StatusServiceUnavailable)
	const otherHost = "other-encrypted-host"
	otherSecret := strings.Repeat("y", 43)
	testRequest(t, server, http.MethodPost, "/api/v1/pair/create", otherSecret, otherHost, testEnrollment,
		protocol.PairCreateRequest{HostID: otherHost}, http.StatusOK, nil)
	request(http.MethodGet, "/api/v1/attachments/"+ref.ID, otherSecret, otherHost, nil, nil, http.StatusNotFound)
	_, downloaded := request(http.MethodGet, "/api/v1/attachments/"+ref.ID, testHostSecret, testHostID, nil, nil, http.StatusOK)
	if !bytes.Equal(downloaded, blob) {
		t.Fatal("Relay did not return the original ciphertext")
	}
	var store attachmentStore
	for range hostAttachmentSlots {
		if !store.reserve(testHostID, 1) {
			t.Fatal("host attachment slot rejected before limit")
		}
	}
	if store.reserve(testHostID, 1) || !store.reserve(otherHost, 1) {
		t.Fatal("one host exhausted another host's quota")
	}
}

func TestAttachmentAuthHostScopeAndSingleDownload(t *testing.T) {
	server := startTestServer(t)
	claim := pairPhone(t, server)
	request := attachmentRequester(t, server)
	const endpoint = "/api/v1/attachments"
	const contents = "relay test content"
	rawHeaders := map[string]string{"X-AGY-Filename": `..\..\CON.txt`, "X-AGY-Mime": "text/plain"}
	request(http.MethodPost, endpoint, "", "", strings.NewReader(contents), rawHeaders, http.StatusUnauthorized)
	request(http.MethodPost, endpoint, testHostSecret, testHostID, strings.NewReader(contents), rawHeaders, http.StatusUnauthorized)
	_, upload := request(http.MethodPost, endpoint, claim.DeviceToken, "other-host", strings.NewReader(contents), rawHeaders, http.StatusOK)
	var ref protocol.AttachmentRef
	if err := json.Unmarshal(upload, &ref); err != nil || ref.ID == "" || ref.Name != "_CON.txt" || ref.Size != int64(len(contents)) || ref.MimeType != "text/plain" || ref.Kind != protocol.AttachmentFile {
		t.Fatalf("invalid upload reference: %+v, error %v", ref, err)
	}
	path := endpoint + "/" + ref.ID
	request(http.MethodGet, path, "", "", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, path, claim.DeviceToken, testHostID, nil, nil, http.StatusUnauthorized)
	const otherSecret = "different-host-secret-with-at-least-32-characters"
	const otherID = "other-host"
	const enrolledPath = "/api/v1/pair/create"
	testRequest(t, server, http.MethodPost, enrolledPath, otherSecret, otherID, testEnrollment,
		protocol.PairCreateRequest{HostID: otherID}, http.StatusOK, nil)
	request(http.MethodGet, path, otherSecret, otherID, nil, nil, http.StatusNotFound)
	request(http.MethodHead, path, testHostSecret, testHostID, nil, nil, http.StatusMethodNotAllowed)

	// A failed response write must leave the staged file available for a new pull.
	handler := server.Config.Handler.(*Server)
	failed := httptest.NewRequest(http.MethodGet, path, nil)
	failed.Header.Set("Authorization", "Bearer "+testHostSecret)
	failed.Header.Set(protocol.HeaderHostID, testHostID)
	handler.ServeHTTP(&failedDownloadWriter{ResponseRecorder: httptest.NewRecorder()}, failed)
	response, download := request(http.MethodGet, path, testHostSecret, testHostID, nil, nil, http.StatusOK)
	if string(download) != contents || response.ContentLength != int64(len(contents)) ||
		response.Header.Get("Content-Type") != ref.MimeType || !strings.Contains(response.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("download metadata/content mismatch: %v %q", response.Header, download)
	}
	request(http.MethodGet, path, testHostSecret, testHostID, nil, nil, http.StatusNotFound)

	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("file", "subfolder/测试.png")
	if err != nil {
		t.Fatal(err)
	}
	image := []byte("\x89PNG\r\n\x1a\n image bytes")
	_, _ = part.Write(image)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	_, upload = request(http.MethodPost, endpoint, claim.DeviceToken, "", &form,
		map[string]string{"Content-Type": writer.FormDataContentType()}, http.StatusOK)
	if err := json.Unmarshal(upload, &ref); err != nil || ref.Name != "测试.png" || ref.Kind != protocol.AttachmentImage || ref.MimeType != "image/png" {
		t.Fatalf("invalid multipart reference: %+v, error %v", ref, err)
	}
	response, download = request(http.MethodGet, endpoint+"/"+ref.ID, testHostSecret, testHostID, nil, nil, http.StatusOK)
	_, params, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
	if err != nil || params["filename"] != ref.Name || !bytes.Equal(download, image) {
		t.Fatalf("Unicode download mismatch: %q, data %q, error %v", response.Header.Get("Content-Disposition"), download, err)
	}
}

type failedDownloadWriter struct{ *httptest.ResponseRecorder }

func (w *failedDownloadWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func attachmentRequester(t *testing.T, server *httptest.Server) func(string, string, string, string, io.Reader, map[string]string, int) (*http.Response, []byte) {
	t.Helper()
	return func(method, path, token, host string, body io.Reader, headers map[string]string, status int) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if host != "" {
			req.Header.Set(protocol.HeaderHostID, host)
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("%s %s: status %d, want %d, body %q, error %v", method, path, resp.StatusCode, status, data, err)
		}
		return resp, data
	}
}

func TestHostAttachmentsRequirePairedDeviceAndSupportRepeatedReads(t *testing.T) {
	server := startTestServer(t)
	claim := pairPhone(t, server)
	request := attachmentRequester(t, server)
	const hostEndpoint = "/api/v1/host/attachments"
	const clientEndpoint = "/api/v1/client/attachments/"
	const originalEndpoint = "/api/v1/attachments"
	const contents = "\x89PNG\r\n\x1a\n image bytes"
	const name = "工作区预览.png"
	rawHeaders := map[string]string{"X-AGY-Filename": `..\` + name, "X-AGY-Mime": "image/png"}
	request(http.MethodPost, hostEndpoint, "", "", strings.NewReader(contents), rawHeaders, http.StatusUnauthorized)
	request(http.MethodPost, hostEndpoint, claim.DeviceToken, testHostID, strings.NewReader(contents), rawHeaders, http.StatusUnauthorized)
	request(http.MethodPost, hostEndpoint, testHostSecret, "", strings.NewReader(contents), rawHeaders, http.StatusUnauthorized)
	start := time.Now()
	_, body := request(http.MethodPost, hostEndpoint, testHostSecret, testHostID, strings.NewReader(contents), rawHeaders, http.StatusOK)
	var ref protocol.AttachmentRef
	if err := json.Unmarshal(body, &ref); err != nil || ref.ID == "" || ref.Name != name ||
		ref.Size != int64(len(contents)) || ref.MimeType != "image/png" || ref.Kind != protocol.AttachmentImage {
		t.Fatalf("invalid host upload reference: %+v, error %v", ref, err)
	}
	handler := server.Config.Handler.(*Server)
	handler.attachments.mu.Lock()
	staged := handler.attachments.files[ref.ID]
	validLifetime := staged != nil && !staged.expiresAt.Before(start.Add(10*time.Minute)) &&
		!staged.expiresAt.After(time.Now().Add(10*time.Minute))
	handler.attachments.mu.Unlock()
	if !validLifetime {
		t.Fatal("host upload did not receive a 10-minute lifetime")
	}
	path := clientEndpoint + ref.ID
	request(http.MethodGet, path, "", "", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, path, testHostSecret, testHostID, nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, originalEndpoint+"/"+ref.ID, testHostSecret, testHostID, nil, nil, http.StatusNotFound)

	const otherHostID = "other-host"
	const otherHostSecret = "separate-host-secret-with-at-least-32-characters"
	var pair protocol.PairCreateResponse
	testRequest(t, server, http.MethodPost, "/api/v1/pair/create", otherHostSecret, otherHostID, testEnrollment,
		protocol.PairCreateRequest{HostID: otherHostID}, http.StatusOK, &pair)
	var otherClaim protocol.PairClaimResponse
	testRequest(t, server, http.MethodPost, "/api/v1/pair/claim", "", "", "",
		protocol.PairClaimRequest{PairToken: pair.PairToken, DeviceName: "Other phone"}, http.StatusOK, &otherClaim)
	request(http.MethodGet, path, otherClaim.DeviceToken, testHostID, nil, nil, http.StatusNotFound)
	for range 2 {
		response, download := request(http.MethodGet, path, claim.DeviceToken, otherHostID, nil, nil, http.StatusOK)
		category, params, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
		if err != nil || category != "attachment" || params["filename"] != name || string(download) != contents ||
			response.Header.Get("Content-Type") != ref.MimeType || response.ContentLength != ref.Size {
			t.Fatalf("reverse download mismatch: %v, %q, %v", response.Header, download, err)
		}
	}
	handler.attachments.mu.Lock()
	staged.expiresAt = time.Now()
	handler.attachments.mu.Unlock()
	request(http.MethodGet, path, claim.DeviceToken, "", nil, nil, http.StatusNotFound)

	_, body = request(http.MethodPost, originalEndpoint, claim.DeviceToken, "", strings.NewReader(contents), rawHeaders, http.StatusOK)
	if err := json.Unmarshal(body, &ref); err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, clientEndpoint+ref.ID, claim.DeviceToken, "", nil, nil, http.StatusNotFound)
	request(http.MethodGet, originalEndpoint+"/"+ref.ID, testHostSecret, testHostID, nil, nil, http.StatusOK)
}

func TestHostAttachmentsAcceptMultipart(t *testing.T) {
	server := startTestServer(t)
	claim := pairPhone(t, server)
	request := attachmentRequester(t, server)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "result.txt")
	if err != nil {
		t.Fatal(err)
	}
	const contents = "multipart from host"
	if _, err := io.WriteString(part, contents); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	_, upload := request(http.MethodPost, "/api/v1/host/attachments", testHostSecret, testHostID, &body,
		map[string]string{"Content-Type": writer.FormDataContentType()}, http.StatusOK)
	var ref protocol.AttachmentRef
	if err := json.Unmarshal(upload, &ref); err != nil || ref.Name != "result.txt" || ref.MimeType != "text/plain" || ref.Size != int64(len(contents)) {
		t.Fatalf("invalid multipart host upload: %+v, error %v", ref, err)
	}
	_, download := request(http.MethodGet, "/api/v1/client/attachments/"+ref.ID, claim.DeviceToken, "", nil, nil, http.StatusOK)
	if string(download) != contents {
		t.Fatalf("multipart file body mismatch: %q", download)
	}
}

func TestAttachmentSizeAndStagingQuota(t *testing.T) {
	directions := []struct {
		name, path string
		host       bool
	}{
		{"device upload", "/api/v1/attachments", false},
		{"host upload", "/api/v1/host/attachments", true},
	}
	for _, direction := range directions {
		t.Run(direction.name, func(t *testing.T) {
			server := startTestServer(t)
			claim := pairPhone(t, server)
			token, hostID := claim.DeviceToken, ""
			if direction.host {
				token, hostID = testHostSecret, testHostID
			}
			checkAttachmentSizes(t, server, direction.path, token, hostID)
		})
	}

	var store attachmentStore
	for _, host := range []string{"host-a", "host-b", "host-c", "host-d"} {
		if !store.reserve(host, hostAttachmentQuota) || store.reserve(host, 1) {
			t.Fatal("in-flight bytes were not charged against the host quota")
		}
	}
	if store.reserve("host-e", 1) {
		t.Fatal("in-flight bytes were not charged against the relay quota")
	}
	for _, host := range []string{"host-a", "host-b", "host-c", "host-d"} {
		store.release(host, hostAttachmentQuota, nil)
	}
	const size = 16
	if !store.reserve(testHostID, size) {
		t.Fatal("released upload did not free its quota")
	}
	now := time.Now()
	file := &stagedAttachment{ref: protocol.AttachmentRef{ID: "sample", Size: size}, hostID: testHostID, expiresAt: now.Add(attachmentTTL)}
	store.release(testHostID, size, file)
	if got, err := store.checkout(file.ref.ID, testHostID, deviceAttachment, now); got != file || err != nil {
		t.Fatalf("checkout: %v, %v", got, err)
	}
	if _, err := store.checkout(file.ref.ID, testHostID, deviceAttachment, now); err != errDownloadBusy {
		t.Fatalf("two concurrent GETs checked out one file: %v", err)
	}
	store.complete(file, false)
	store.expire(file.expiresAt)
	if len(store.files) != 0 || store.used != 0 {
		t.Fatalf("expired attachment retained: %v, %d bytes", store.files, store.used)
	}
	if !store.reserve(testHostID, hostAttachmentQuota) {
		t.Fatal("expired upload did not free its quota")
	}
	delivered := &stagedAttachment{
		ref: protocol.AttachmentRef{ID: "delivery", Size: hostAttachmentQuota}, hostID: testHostID,
		origin: hostAttachment, expiresAt: now.Add(hostAttachmentTTL),
	}
	store.release(testHostID, hostAttachmentQuota, delivered)
	for range 2 {
		if got, err := store.checkout(delivered.ref.ID, testHostID, hostAttachment, now); got != delivered || err != nil {
			t.Fatalf("reverse attachment checkout: %v, %v", got, err)
		}
	}
	store.complete(delivered, true)
	store.expire(delivered.expiresAt)
	if store.reserve(testHostID, 1) {
		t.Fatal("active reverse download was freed from quota at expiry")
	}
	if got, _ := store.checkout(delivered.ref.ID, testHostID, hostAttachment, delivered.expiresAt); got != nil {
		t.Fatal("expired reverse attachment admitted a new download")
	}
	store.complete(delivered, true)
	store.expire(delivered.expiresAt)
	if len(store.files) != 0 || store.used != 0 {
		t.Fatalf("expired reverse attachment retained: %v, %d bytes", store.files, store.used)
	}
}

func checkAttachmentSizes(t *testing.T, server *httptest.Server, path, token, hostID string) {
	t.Helper()
	for _, test := range []struct {
		name   string
		size   int64
		known  bool
		status int
	}{
		{"oversized known", protocol.MaxAttachmentBytes + 1, true, http.StatusRequestEntityTooLarge},
		{"oversized streaming", protocol.MaxAttachmentBytes + 1, false, http.StatusRequestEntityTooLarge},
		{"at limit", protocol.MaxAttachmentBytes, true, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, _ := http.NewRequest(http.MethodPost, server.URL+path, io.LimitReader(zeroStream{}, test.size))
			if test.known {
				request.ContentLength = test.size
			}
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set(protocol.HeaderHostID, hostID)
			request.Header.Set("X-AGY-Filename", "size.bin")
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != test.status {
				t.Fatalf("upload status %d, want %d, body %q, error %v", response.StatusCode, test.status, data, err)
			}
			if test.status == http.StatusRequestEntityTooLarge && !bytes.Contains(data, []byte(errUploadSize.Error())) {
				t.Fatalf("response missing size error: %s", data)
			}
		})
	}
}

type zeroStream struct{}

func (zeroStream) Read(buffer []byte) (int, error) {
	clear(buffer)
	return len(buffer), nil
}
