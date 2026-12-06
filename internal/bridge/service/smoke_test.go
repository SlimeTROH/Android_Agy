package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/internal/relay"
	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

func TestEncryptedBridgeThroughPublicRelay(t *testing.T) {
	const hostID, sessionID = "host-e2ee-fixture", "sensitive-conversation-id"
	const prompt, title = "private prompt example", "private conversation title"
	keyText, err := e2ee.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	id := identity{ID: hostID, Secret: strings.Repeat("s", 43), E2EEKey: keyText}
	key := smokeKey(t, id)
	store, err := auth.Open(filepath.Join(t.TempDir(), "relay.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	hub, err := relay.New(relay.Config{Store: store, PublicURL: origin, OpenEnrollment: true})
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/pair/create" {
			raw, err := io.ReadAll(r.Body)
			if err != nil || bytes.Contains(raw, []byte(keyText)) || bytes.Contains(raw, []byte("e2eeKey")) {
				t.Error("Bridge sent key material to Relay")
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		hub.ServeHTTP(w, r)
	})
	server.Start()
	defer server.Close()
	defer hub.Close()
	pending := newEventQueue(io.Discard)
	host := &remoteHost{id: id, key: key, name: "Local PC name", pending: pending,
		socketURL: "ws" + strings.TrimPrefix(origin, "http") + "/ws/host", restURL: origin, output: io.Discard, errors: io.Discard}
	host.execute = func(_ context.Context, request protocol.Envelope) protocol.Envelope {
		var input protocol.SessionSend
		if json.Unmarshal(request.Data, &input) != nil || request.Method != protocol.MethodSessionsSend ||
			input.Text != prompt || request.SessionID != sessionID {
			t.Error("Bridge did not receive the authenticated request")
		}
		pending.push(protocol.Envelope{Version: protocol.Version, HostID: hostID, SessionID: sessionID,
			Type: protocol.TypeEvent, Method: protocol.MethodSessionStatus, Data: protocol.JSON(protocol.SessionSummary{ID: sessionID, Title: title})})
		return request.Reply(map[string]string{"title": title})
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); host.run(ctx) }()
	defer func() { cancel(); <-done; host.commands.Wait() }()
	waitFor(t, "public relay host registration", host.online.Load)
	pairer := newPairing(host, "relay", origin, "", server.Client().Transport)
	if _, err := pairer.rotate(ctx); err != nil {
		t.Fatal(err)
	}
	qr := pairer.status().QRPayload
	if qr == nil || qr.E2EEKey != keyText || qr.HostName != host.name {
		t.Fatal("local QR did not include the Bridge key")
	}
	var claim protocol.PairClaimResponse
	status, err := smokeHTTP(server.Client(), http.MethodPost, origin+"/api/v1/pair/claim", nil,
		protocol.PairClaimRequest{PairToken: qr.PairToken, DeviceName: "Fixture"}, &claim)
	if err != nil || status != http.StatusOK {
		t.Fatalf("claim HTTP %d: %v", status, err)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(claim.WSURL, http.Header{"Authorization": {"Bearer " + claim.DeviceToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	assertOpaque := func(frame protocol.Envelope) {
		t.Helper()
		raw := protocol.JSON(frame)
		if frame.Method != protocol.MethodEncryptedFrame || frame.SessionID != e2ee.SessionBucket(key, sessionID) || frame.Error != nil {
			t.Fatal("content was not routed as an opaque E2EE frame")
		}
		for _, secret := range []string{keyText, title, prompt, sessionID} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("plaintext was present in a routed frame")
			}
		}
	}
	const requestID = "fixture-request"
	inner := protocol.EncryptedInner{Method: protocol.MethodSessionsSend, SessionID: sessionID,
		ReqID: requestID, Dir: e2ee.ClientToHost, Data: protocol.JSON(protocol.SessionSend{Text: prompt})}
	request, err := e2ee.SealFrame(key, hostID, protocol.TypeRequest, inner)
	if err != nil {
		t.Fatal(err)
	}
	request.ID = requestID
	assertOpaque(request)
	if err := conn.WriteJSON(request); err != nil {
		t.Fatal(err)
	}
	for got := 0; got < 2; {
		var frame protocol.Envelope
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if frame.Method == protocol.MethodHostStatus {
			continue
		}
		assertOpaque(frame)
		if frame.Type == protocol.TypeResponse && frame.ID != requestID {
			t.Fatal("Relay did not restore the client correlation ID")
		}
		body := smokeOpen(t, id, frame, requestID)
		if body.SessionID != sessionID || !bytes.Contains(body.Data, []byte(title)) {
			t.Fatal("encrypted response or event could not be authenticated")
		}
		got++
	}
	var replay protocol.ReplayResponse
	smokeCall(t, conn, id, sessionID, protocol.MethodEventsReplay, protocol.ReplayRequest{}, &replay)
	if len(replay.Events) != 1 {
		t.Fatalf("expected one retained encrypted event, got %d", len(replay.Events))
	}
	assertOpaque(replay.Events[0])
	request.ID = "relay-replay-attempt"
	if err := conn.WriteJSON(request); err != nil {
		t.Fatal(err)
	}
	var replayed protocol.Envelope
	if err := conn.ReadJSON(&replayed); err != nil {
		t.Fatal(err)
	}
	assertOpaque(replayed)
	if duplicate := smokeOpen(t, id, replayed, requestID); duplicate.Error == nil || duplicate.Error.Code != protocol.CodeConflict {
		t.Fatal("replayed encrypted request was accepted")
	}
	legacy := protocol.Envelope{Version: protocol.Version, HostID: hostID, Type: protocol.TypeRequest, ID: "legacy-attempt", Method: protocol.MethodHostStatus}
	if err := conn.WriteJSON(legacy); err != nil {
		t.Fatal(err)
	}
	var denied protocol.Envelope
	if err := conn.ReadJSON(&denied); err != nil || denied.Error == nil || denied.Error.Code != protocol.CodeForbidden {
		t.Fatal("upgraded Bridge accepted a plaintext request")
	}
}

func TestBackendSmoke(t *testing.T) {
	if os.Getenv("AGY_BACKEND_SMOKE") != "1" {
		t.Skip("set AGY_BACKEND_SMOKE=1 and AGY_SMOKE_CLI to run the Windows binaries against the installed engines")
	}
	cli := os.Getenv("AGY_SMOKE_CLI")
	if cli == "" {
		t.Fatal("AGY_SMOKE_CLI must point to the installed agy executable")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	for _, mode := range []string{"direct", "relay"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			address := freeAddress(t)
			origin := "http://" + address
			pairAddress := freeAddress(t)
			_, pairPort, _ := net.SplitHostPort(pairAddress)
			pairOrigin := "http://" + pairAddress
			bridgeState := filepath.Join(dir, "bridge")
			workspace := t.TempDir()
			bridgeArgs := []string{
				"--mode", mode, "--pair-port", pairPort, "--state-dir", bridgeState,
				"--workspace", workspace, "--agy", cli, "--agy-home", filepath.Join(dir, "cli-home"),
			}
			if mode == "relay" {
				key := "androidagy-smoke-enrollment-key-local-only"
				startBinary(t, root, dir, "relay", "--listen", address, "--public-url", origin,
					"--enrollment-key", key, "--state-dir", filepath.Join(dir, "relay"))
				bridgeArgs = append(bridgeArgs, "--relay", "ws://"+address+"/ws/host", "--enrollment-key", key)
			} else {
				_, port, _ := net.SplitHostPort(address)
				bridgeArgs = append(bridgeArgs, "--listen", "0.0.0.0:"+port, "--public-url", origin)
			}
			startBinary(t, root, dir, "bridge", bridgeArgs...)
			waitFor(t, "relay health", func() bool {
				status, _ := smokeHTTP(client, http.MethodGet, origin+"/api/v1/health", nil, nil, nil)
				return status == http.StatusOK
			})
			waitFor(t, "local pairing QR and connected host", func() bool {
				var state struct {
					Online bool   `json:"online"`
					Code   string `json:"pairCode"`
					SVG    string `json:"svg"`
				}
				status, _ := smokeHTTP(client, http.MethodGet, pairOrigin+"/pair/status", nil, nil, &state)
				return status == http.StatusOK && state.Online && len(state.Code) == 6 && strings.HasPrefix(state.SVG, "<svg")
			})
			status, err := smokeHTTP(client, http.MethodGet, pairOrigin+"/pair", nil, nil, nil)
			if err != nil || status != http.StatusOK {
				t.Fatalf("pairing page HTTP %d: %v", status, err)
			}
			id, err := loadIdentity(filepath.Join(bridgeState, "host.json"))
			if err != nil {
				t.Fatal(err)
			}
			headers := http.Header{"Authorization": {"Bearer " + id.Secret}, protocol.HeaderHostID: {id.ID}}
			var pair protocol.PairCreateResponse
			status, err = smokeHTTP(client, http.MethodPost, origin+"/api/v1/pair/create", headers,
				protocol.PairCreateRequest{HostID: id.ID}, &pair)
			if err != nil || status/100 != 2 || len(pair.PairCode) != 6 || pair.QR.HostID != id.ID {
				t.Fatalf("pair/create HTTP %d: %v, invalid pairing response", status, err)
			}
			t.Logf("pair/create HTTP %d, QR origin %s", status, pair.QR.RelayURL)
			claimRequest := protocol.PairClaimRequest{DeviceName: "Smoke Android"}
			if mode == "direct" {
				claimRequest.PairCode = pair.PairCode
			} else {
				claimRequest.PairToken = pair.PairToken
			}
			var claimed protocol.PairClaimResponse
			status, err = smokeHTTP(client, http.MethodPost, origin+"/api/v1/pair/claim", nil, claimRequest, &claimed)
			if err != nil || status/100 != 2 || claimed.HostID != id.ID || claimed.DeviceToken == "" {
				t.Fatalf("pair/claim HTTP %d: %v, invalid claim response", status, err)
			}
			t.Logf("pair/claim HTTP %d, client WebSocket %s", status, claimed.WSURL)
			auth := http.Header{"Authorization": {"Bearer " + claimed.DeviceToken}}
			var hosts protocol.HostsList
			status, err = smokeHTTP(client, http.MethodGet, origin+"/api/v1/hosts", auth, nil, &hosts)
			if err != nil || status != http.StatusOK || len(hosts.Hosts) != 1 || !hosts.Hosts[0].Online || hosts.Hosts[0].ID != id.ID {
				t.Fatalf("hosts HTTP %d: %v, invalid host list", status, err)
			}
			dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
			conn, _, err := dialer.Dial(claimed.WSURL, auth)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			var host protocol.HostStatus
			smokeCall(t, conn, id, "", protocol.MethodHostStatus, nil, &host)
			if !host.Host.Online || host.Host.Mode != mode || len(host.Engines) != 2 ||
				!host.Engines[0].Available || !host.Engines[1].Available {
				t.Fatalf("unexpected host.status: %+v", host)
			}
			t.Logf("host.status online=%t mode=%s ACP=%t Desktop=%t", host.Host.Online, mode, host.Engines[0].Available, host.Engines[1].Available)
			var models protocol.ModelList
			smokeCall(t, conn, id, "", protocol.MethodModelsList, nil, &models)
			if len(models.Models) == 0 {
				t.Fatal("models.list returned no real models")
			}
			t.Logf("models.list models=%d", len(models.Models))
			var sessions protocol.SessionsList
			smokeCall(t, conn, id, "", protocol.MethodSessionsList, nil, &sessions)
			var desktopID string
			var desktopCount int
			for _, session := range sessions.Sessions {
				if session.Engine == protocol.EngineDesktop {
					desktopCount++
					desktopID = session.ID
				}
			}
			if desktopCount == 0 {
				t.Fatalf("sessions.list did not return real Desktop conversations: %+v", sessions.Engines)
			}
			t.Logf("sessions.list sessions=%d desktop=%d", len(sessions.Sessions), desktopCount)
			var details protocol.SessionDetail
			smokeCall(t, conn, id, desktopID, protocol.MethodSessionsGet, protocol.SessionGet{HistoryLimit: 10}, &details)
			if details.Session.ID != desktopID || details.Session.Engine != protocol.EngineDesktop {
				t.Fatal("sessions.get returned the wrong Desktop conversation")
			}
			t.Logf("sessions.get read Desktop conversation, history events=%d", len(details.History))
			smokeProjectsAndAttachments(t, client, conn, origin, workspace, id, auth)
			if mode == "direct" {
				smokeSessionConfiguration(t, conn, id, workspace)
				var quota protocol.QuotaSummary
				smokeCall(t, conn, id, "", protocol.MethodQuotaGet, nil, &quota)
				if len(quota.Groups) == 0 {
					t.Fatal("quota.get did not return live Desktop quota groups")
				}
				t.Logf("quota.get Desktop groups=%d", len(quota.Groups))
			}
		})
	}
}

func smokeSessionConfiguration(t *testing.T, conn *websocket.Conn, host identity, workspace string) {
	t.Helper()
	var original protocol.SessionSummary
	smokeCall(t, conn, host, "", protocol.MethodSessionsCreate, protocol.SessionCreate{
		Engine: protocol.EngineACP, CWD: workspace, Title: "ACP configuration smoke",
	}, &original)
	smokeChangeConfiguration(t, conn, host, original)
}

func smokeChangeConfiguration(t *testing.T, conn *websocket.Conn, host identity, original protocol.SessionSummary) {
	t.Helper()
	var effort string
	for _, option := range original.AvailableEfforts {
		if option != "" && option != original.Effort {
			effort = option
			break
		}
	}
	if effort == "" {
		t.Fatalf("ACP did not advertise a different effort: %v", original.AvailableEfforts)
	}
	var updated protocol.SessionSummary
	smokeCall(t, conn, host, original.ID, protocol.MethodSessionsUpdate, protocol.SessionUpdate{Effort: &effort}, &updated)
	if updated.Effort != effort {
		t.Fatalf("sessions.update returned effort %q, want %q", updated.Effort, effort)
	}
	base := strings.TrimSuffix(updated.Model, "-"+effort)
	var model string
	for _, option := range updated.AvailableModels {
		if option.ID != "" && option.ID != base && !strings.HasPrefix(option.ID, base+"-") {
			model = option.ID
			break
		}
	}
	if model == "" {
		t.Fatalf("ACP did not advertise a different model: %v", updated.AvailableModels)
	}
	smokeCall(t, conn, host, original.ID, protocol.MethodSessionsUpdate, protocol.SessionUpdate{Model: &model}, &updated)
	if updated.Model != model && !strings.HasPrefix(updated.Model, model+"-") {
		t.Fatalf("sessions.update returned model %q, want %q", updated.Model, model)
	}
	var details protocol.SessionDetail
	smokeCall(t, conn, host, original.ID, protocol.MethodSessionsGet, protocol.SessionGet{HistoryLimit: 1}, &details)
	if details.Session.Model != updated.Model || details.Session.Effort != updated.Effort {
		t.Fatalf("sessions.get did not reflect updated model and effort: %+v", details.Session)
	}
	t.Logf("sessions.update live effort=%s, model=%s, sessions.get reflects updated configuration", effort, updated.Model)
}

func smokeProjectsAndAttachments(t *testing.T, client *http.Client, conn *websocket.Conn, origin, workspace string, host identity, deviceHeaders http.Header) {
	t.Helper()
	var projects protocol.ProjectList
	smokeCall(t, conn, host, "", protocol.MethodProjectsList, nil, &projects)
	workspaceProject := protocol.ACPProjectID(workspace)
	found := false
	for _, project := range projects.Projects {
		if project.Engine == protocol.EngineACP && project.ID == workspaceProject && project.Path == workspace && project.Name != "" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("projects.list did not include the configured workspace: %+v", projects.Projects)
	}
	t.Logf("projects.list projects=%d", len(projects.Projects))

	const contents = "AndroidAgy two-mode attachment verification\n"
	key := smokeKey(t, host)
	sealed, err := e2ee.SealBlob(key, host.ID, e2ee.ClientToHost, []byte(contents))
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, origin+"/api/v1/attachments", bytes.NewReader(sealed))
	if err != nil {
		t.Fatal(err)
	}
	request.Header = deviceHeaders.Clone()
	request.Header.Set("X-AGY-Filename", protocol.EncryptedAttachmentName)
	request.Header.Set("Content-Type", protocol.EncryptedAttachmentMIME)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var ref protocol.AttachmentRef
	decodeErr := json.NewDecoder(response.Body).Decode(&ref)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || decodeErr != nil || ref.ID == "" || ref.Size != int64(len(sealed)) {
		t.Fatalf("attachments POST HTTP %d: invalid reference %+v (%v)", response.StatusCode, ref, decodeErr)
	}
	ref.Name, ref.MimeType, ref.Size, ref.CiphertextSHA256 = "bridge-smoke.txt", "text/plain", int64(len(contents)), e2ee.BlobDigest(sealed)
	var session protocol.SessionSummary
	smokeCall(t, conn, host, "", protocol.MethodSessionsCreate, protocol.SessionCreate{
		Engine: protocol.EngineACP, CWD: workspace, Title: "Attachment smoke",
		Prompt: "Reply with OK and do not use tools.", Attachments: []protocol.AttachmentRef{ref},
	}, &session)
	if session.ID == "" || session.ProjectID != workspaceProject || session.InitialPromptError != "" {
		t.Fatalf("sessions.create did not start the initial attachment prompt: %+v", session)
	}
	var details protocol.SessionDetail
	smokeCall(t, conn, host, session.ID, protocol.MethodSessionsGet, protocol.SessionGet{HistoryLimit: 20}, &details)
	var localPath string
	for _, event := range details.History {
		if event.Type != protocol.EventUserMessage || len(event.Data) == 0 {
			continue
		}
		var data protocol.UserMessageData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			continue
		}
		for _, attachment := range data.Attachments {
			if attachment.ID == ref.ID && attachment.Name == ref.Name && attachment.Size == ref.Size {
				localPath = attachment.LocalPath
			}
		}
	}
	if filepath.Dir(localPath) != filepath.Join(workspace, ".androidagy-uploads", session.ID) {
		t.Fatalf("sessions.get did not return the saved attachment under the session workspace: %q", localPath)
	}
	if data, err := os.ReadFile(localPath); err != nil || string(data) != contents {
		t.Fatalf("saved attachment bytes: %q (%v)", data, err)
	}
	hostHeaders := http.Header{"Authorization": {"Bearer " + host.Secret}, protocol.HeaderHostID: {host.ID}}
	status, err := smokeHTTP(client, http.MethodGet, origin+"/api/v1/attachments/"+ref.ID, hostHeaders, nil, nil)
	if err != nil || status != http.StatusNotFound {
		t.Fatalf("attachment remained on relay after successful pull: HTTP %d (%v)", status, err)
	}
	var cancelled struct{}
	smokeCall(t, conn, host, session.ID, protocol.MethodSessionsCancel, nil, &cancelled)
	t.Logf("attachments POST HTTP 200, sessions.create initial attachment saved %d bytes, consumed attachment GET HTTP %d", ref.Size, status)
	smokeFileDelivery(t, client, conn, origin, workspace, host, session.ID, deviceHeaders)
}

func smokeFileDelivery(t *testing.T, client *http.Client, conn *websocket.Conn, origin, workspace string, host identity, sessionID string, deviceHeaders http.Header) {
	t.Helper()
	const name = "workspace-download-smoke.txt"
	const contents = "AndroidAgy workspace file delivery smoke\r\n"
	if err := os.WriteFile(filepath.Join(workspace, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	var files protocol.FilesListResponse
	smokeCall(t, conn, host, sessionID, protocol.MethodFilesList, protocol.FilesListRequest{}, &files)
	var entry protocol.FileEntry
	for _, file := range files.Entries {
		if file.Name == name {
			entry = file
			break
		}
	}
	if files.Root == "" || files.CurrentPath != "" || entry.IsDir || entry.Path != name || entry.Size != int64(len(contents)) {
		t.Fatalf("files.list did not return the workspace file: %+v in %+v", entry, files)
	}
	var attachment protocol.AttachmentRef
	smokeCall(t, conn, host, sessionID, protocol.MethodFilesDownload, protocol.FilesDownloadRequest{Path: entry.Path}, &attachment)
	if attachment.ID == "" || attachment.Name != name || attachment.Size != entry.Size {
		t.Fatalf("files.download returned an invalid attachment reference: %+v", attachment)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		request, err := http.NewRequest(http.MethodGet, origin+"/api/v1/client/attachments/"+attachment.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header = deviceHeaders.Clone()
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, int64(len(contents))+64))
		_ = response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || e2ee.BlobDigest(data) != attachment.CiphertextSHA256 {
			t.Fatalf("device download %d returned HTTP %d or unexpected ciphertext (%v)", attempt, response.StatusCode, err)
		}
		plain, err := e2ee.OpenBlob(smokeKey(t, host), host.ID, e2ee.HostToClient, data)
		if err != nil || string(plain) != contents {
			t.Fatalf("device download %d could not decrypt the file: %v", attempt, err)
		}
	}
	t.Logf("files.list found %s, files.download staged %d bytes, both paired-device downloads returned HTTP 200 and exact bytes", entry.Path, attachment.Size)
}

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func startBinary(t *testing.T, root, temp, name string, args ...string) {
	t.Helper()
	logPath := filepath.Join(temp, name+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(root, "bin", "agy-"+name+".exe"), args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = root, logFile, logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = logFile.Close()
		if t.Failed() {
			data, _ := os.ReadFile(logPath)
			for _, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, "listening") || strings.Contains(line, "WebSocket") || strings.HasPrefix(line, "Pairing code:") {
					t.Logf("%s: %s", name, line)
				}
			}
		}
	})
}

func waitFor(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func smokeHTTP(client *http.Client, method, url string, headers http.Header, body, output any) (int, error) {
	var source io.Reader
	if body != nil {
		source = bytes.NewReader(protocol.JSON(body))
	}
	request, err := http.NewRequestWithContext(context.Background(), method, url, source)
	if err != nil {
		return 0, err
	}
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 || output == nil {
		_, _ = io.Copy(io.Discard, response.Body)
		return response.StatusCode, nil
	}
	return response.StatusCode, json.NewDecoder(response.Body).Decode(output)
}

func smokeKey(t *testing.T, host identity) []byte {
	t.Helper()
	key, err := e2ee.ParseKey(host.E2EEKey)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func smokeOpen(t *testing.T, host identity, frame protocol.Envelope, requestID string) protocol.Envelope {
	t.Helper()
	if frame.Method == protocol.MethodEncryptedFrame && frame.Error == nil {
		inner, err := e2ee.OpenFrame(smokeKey(t, host), frame, requestID)
		if err != nil {
			t.Fatal(err)
		}
		frame.Method, frame.SessionID, frame.Data, frame.Error = inner.Method, inner.SessionID, inner.Data, inner.Error
	}
	return frame
}

func smokeCall(t *testing.T, conn *websocket.Conn, host identity, sessionID, method string, payload, output any, observe ...func(protocol.Envelope)) {
	t.Helper()
	id := rand.Text()
	key := smokeKey(t, host)
	request := protocol.Envelope{Version: protocol.Version, Type: protocol.TypeRequest, ID: id, Method: method, HostID: host.ID, SessionID: sessionID}
	if payload != nil {
		request.Data = protocol.JSON(payload)
	}
	if method == protocol.MethodEventsReplay {
		request.SessionID = e2ee.SessionBucket(key, sessionID)
	} else {
		sealed, err := e2ee.SealFrame(key, host.ID, protocol.TypeRequest, protocol.EncryptedInner{Method: method, SessionID: sessionID,
			ReqID: id, Dir: e2ee.ClientToHost, Data: request.Data})
		if err != nil {
			t.Fatal(err)
		}
		request = sealed
		request.ID = id
	}
	if err := conn.WriteJSON(request); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(55 * time.Second))
	for {
		var response protocol.Envelope
		if err := conn.ReadJSON(&response); err != nil {
			t.Fatal(fmt.Errorf("%s: %w", method, err))
		}
		response = smokeOpen(t, host, response, id)
		for _, observer := range observe {
			observer(response)
		}
		if response.Type == protocol.TypeResponse && response.ID == request.ID {
			if response.Error != nil {
				t.Fatalf("%s: %s: %s", method, response.Error.Code, response.Error.Message)
			}
			if err := json.Unmarshal(response.Data, output); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}
