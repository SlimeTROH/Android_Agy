package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

const (
	testEnrollment = "enrollment-key-with-at-least-32-characters"
	testHostSecret = "host-secret-with-at-least-32-characters"
	testHostID     = "pc-test"
)

func TestOpenEnrollmentLimitsAndHostOwnership(t *testing.T) {
	store, err := auth.Open(filepath.Join(t.TempDir(), "auth.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(Config{Store: store, PublicURL: "https://relay.example", OpenEnrollment: true, MaxHosts: 11})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	pair := func(ip, id, secret string, expected int) protocol.PairCreateResponse {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/pair/create",
			bytes.NewReader(protocol.JSON(protocol.PairCreateRequest{HostID: id})))
		r.RemoteAddr = ip + ":44001"
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("pair/create for %s returned %d, expected %d", id, w.Code, expected)
		}
		var response protocol.PairCreateResponse
		if expected == http.StatusOK && (json.Unmarshal(w.Body.Bytes(), &response) != nil || response.QR.E2EEKey != "") {
			t.Fatal("Relay pairing response is invalid")
		}
		return response
	}
	info := httptest.NewRecorder()
	server.ServeHTTP(info, httptest.NewRequest(http.MethodGet, "/api/v1/relay/info", nil))
	var status map[string]any
	if info.Code != http.StatusOK || json.Unmarshal(info.Body.Bytes(), &status) != nil ||
		status["openEnrollment"] != true || status["e2eeSupported"] != true {
		t.Fatalf("wrong relay info: %d %v", info.Code, status)
	}
	for i := 0; i < 10; i++ {
		pair("192.0.2.1", fmt.Sprintf("pc-%d", i), testHostSecret, http.StatusOK)
	}
	pair("192.0.2.1", "pc-10", testHostSecret, http.StatusTooManyRequests)
	pair("192.0.2.1", "pc-0", testHostSecret, http.StatusOK)
	pair("192.0.2.1", "pc-0", strings.Repeat("x", 32), http.StatusUnauthorized)
	pair("192.0.2.2", "pc-10", strings.Repeat("t", 32), http.StatusOK)
	pair("192.0.2.2", "pc-11", testHostSecret, http.StatusServiceUnavailable)
	fixture := pair("192.0.2.2", "pc-10", strings.Repeat("t", 32), http.StatusOK)
	_, token, err := store.ClaimPairing("", fixture.PairToken, "Opaque client")
	if err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest(http.MethodPost, "/api/v1/attachments", strings.NewReader("plaintext fixture"))
	upload.Header.Set("Authorization", "Bearer "+token)
	upload.Header.Set("X-AGY-Filename", "private.txt")
	rejected := httptest.NewRecorder()
	server.ServeHTTP(rejected, upload)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("public Relay accepted a plaintext attachment: %d", rejected.Code)
	}
}

func startTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	store, err := auth.Open(filepath.Join(t.TempDir(), "auth.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewUnstartedServer(nil)
	server, err := New(Config{
		Store: store, EnrollmentKey: testEnrollment, PublicURL: "http://" + httpServer.Listener.Addr().String(),
		Mode: "direct", ReplayEvents: 2,
	})
	if err != nil {
		_ = httpServer.Listener.Close()
		t.Fatal(err)
	}
	httpServer.Config.Handler = server
	httpServer.Start()
	t.Cleanup(httpServer.Close)
	t.Cleanup(func() { _ = server.Close() })
	return httpServer
}

func testRequest(t *testing.T, server *httptest.Server, method, path, secret, hostID, enroll string, request any, status int, out any) {
	t.Helper()
	var body io.Reader
	if request != nil {
		body = bytes.NewReader(protocol.JSON(request))
	}
	req, err := http.NewRequest(method, server.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	req.Header.Set(protocol.HeaderHostID, hostID)
	req.Header.Set(protocol.HeaderEnrollmentKey, enroll)
	req.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		message, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, resp.StatusCode, status, message)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
}

func createPair(t *testing.T, server *httptest.Server) protocol.PairCreateResponse {
	t.Helper()
	var pair protocol.PairCreateResponse
	testRequest(t, server, http.MethodPost, "/api/v1/pair/create", testHostSecret, testHostID, testEnrollment,
		protocol.PairCreateRequest{HostID: testHostID, HostName: "Desktop 桌面"}, http.StatusOK, &pair)
	if len(pair.PairCode) != 6 || pair.QR.RelayURL != server.URL || pair.QR.PairToken != pair.PairToken || pair.QR.HostID != testHostID {
		t.Fatalf("invalid pairing response: %+v", pair)
	}
	return pair
}

func pairPhone(t *testing.T, server *httptest.Server) protocol.PairClaimResponse {
	t.Helper()
	pair := createPair(t, server)
	var claim protocol.PairClaimResponse
	request := protocol.PairClaimRequest{PairToken: pair.PairToken, DeviceName: "Android 手机"}
	testRequest(t, server, http.MethodPost, "/api/v1/pair/claim", "", "", "", request, http.StatusOK, &claim)
	if claim.HostID != testHostID || claim.DeviceToken == "" || claim.DeviceID == "" || claim.WSURL != wsURL(server, "/ws/client") {
		t.Fatalf("invalid pair claim: %+v", claim)
	}
	testRequest(t, server, http.MethodPost, "/api/v1/pair/claim", "", "", "", request, http.StatusUnauthorized, nil)
	return claim
}

func wsURL(server *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + path
}

func dial(t *testing.T, address, secret, hostID, enroll string, status int) *websocket.Conn {
	t.Helper()
	var headers = make(http.Header)
	headers.Set("Authorization", "Bearer "+secret)
	headers.Set(protocol.HeaderHostID, hostID)
	headers.Set(protocol.HeaderEnrollmentKey, enroll)
	conn, response, err := websocket.DefaultDialer.Dial(address, headers)
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}
	if response == nil || response.StatusCode != status {
		t.Fatalf("dial %s returned %+v (%v), want %d", address, response, err, status)
	}
	if status != http.StatusSwitchingProtocols {
		if err == nil {
			t.Fatal("unauthorized WebSocket was accepted")
		}
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func writeFrame(t *testing.T, conn *websocket.Conn, frame protocol.Envelope) {
	t.Helper()
	if err := conn.WriteJSON(frame); err != nil {
		t.Fatal(err)
	}
}

func readFrame(t *testing.T, conn *websocket.Conn) protocol.Envelope {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var frame protocol.Envelope
	if err := conn.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	return frame
}

func wantPresence(t *testing.T, conn *websocket.Conn, online bool) {
	t.Helper()
	frame := readFrame(t, conn)
	var host protocol.HostInfo
	if err := json.Unmarshal(frame.Data, &host); err != nil || frame.Method != protocol.MethodHostStatus || frame.Type != protocol.TypeEvent ||
		host.ID != testHostID || host.Name != "Desktop 桌面" || host.Online != online || host.Mode != "direct" {
		t.Fatalf("want online=%t presence, got %+v %+v (%v)", online, frame, host, err)
	}
}

func request(id, method string) protocol.Envelope {
	return protocol.Envelope{Version: protocol.Version, Type: protocol.TypeRequest, ID: id, Method: method, HostID: testHostID}
}

func TestRelayRoutingReplayAndRevocation(t *testing.T) {
	server := startTestServer(t)
	testRequest(t, server, http.MethodGet, "/api/v1/health", "", "", "", nil, http.StatusOK, nil)
	testRequest(t, server, http.MethodPost, "/api/v1/pair/create", testHostSecret, testHostID, "",
		protocol.PairCreateRequest{HostID: testHostID}, http.StatusUnauthorized, nil)
	claim := pairPhone(t, server)
	clientA := dial(t, claim.WSURL, claim.DeviceToken, "", "", http.StatusSwitchingProtocols)
	wantPresence(t, clientA, false)

	host := dial(t, wsURL(server, "/ws/host"), testHostSecret, testHostID, "", http.StatusSwitchingProtocols)
	wantPresence(t, clientA, true)
	clientB := dial(t, claim.WSURL, claim.DeviceToken, "", "", http.StatusSwitchingProtocols)
	wantPresence(t, clientB, true)
	dial(t, wsURL(server, "/ws/host"), strings.Repeat("h", 32), testHostID, testEnrollment, http.StatusUnauthorized)
	var hostList struct {
		Hosts []protocol.HostInfo `json:"hosts"`
	}
	testRequest(t, server, http.MethodGet, "/api/v1/hosts", claim.DeviceToken, "", "", nil, http.StatusOK, &hostList)
	if len(hostList.Hosts) != 1 || !hostList.Hosts[0].Online {
		t.Fatalf("invalid paired hosts: %+v", hostList)
	}

	command := request("1", protocol.MethodHostStatus)
	command.HostID = "another-host"
	writeFrame(t, clientA, command)
	if got := readFrame(t, clientA); got.Error == nil || got.Error.Code != protocol.CodeForbidden {
		t.Fatalf("cross-host request: %+v", got)
	}
	command.HostID = testHostID
	writeFrame(t, clientA, command)
	first := readFrame(t, host)
	writeFrame(t, clientB, command)
	second := readFrame(t, host)
	if first.ID == second.ID || first.ID == command.ID || first.Method != command.Method || second.HostID != testHostID {
		t.Fatalf("incorrectly routed commands: %+v, %+v", first, second)
	}
	writeFrame(t, host, second.Reply(map[string]int{"client": 2}))
	writeFrame(t, host, first.Reply(map[string]int{"client": 1}))
	for i, client := range []*websocket.Conn{clientA, clientB} {
		got := readFrame(t, client)
		var data map[string]int
		if err := json.Unmarshal(got.Data, &data); err != nil || got.ID != command.ID || got.Type != protocol.TypeResponse || data["client"] != i+1 {
			t.Fatalf("client %d got wrong response: %+v (%v)", i+1, got, err)
		}
	}

	screenshot := request("screenshot", protocol.MethodHostScreenshot)
	screenshot.Data = protocol.JSON(protocol.HostScreenshotRequest{Display: 1})
	writeFrame(t, clientA, screenshot)
	capture := readFrame(t, host)
	if capture.Method != screenshot.Method || capture.SessionID != "" || string(capture.Data) != string(screenshot.Data) {
		t.Fatalf("screenshot request was not forwarded: %+v", capture)
	}
	writeFrame(t, host, capture.Reply(protocol.HostScreenshotResponse{MimeType: "image/jpeg", DataBase64: "AQID"}))
	reply := readFrame(t, clientA)
	var image protocol.HostScreenshotResponse
	if err := json.Unmarshal(reply.Data, &image); err != nil || reply.ID != screenshot.ID || reply.Method != screenshot.Method ||
		image.MimeType != "image/jpeg" || image.DataBase64 != "AQID" {
		t.Fatalf("screenshot response was not forwarded: %+v (%v)", reply, err)
	}

	event := protocol.Envelope{
		Version: protocol.Version, Type: protocol.TypeEvent, Method: protocol.MethodTimelineEvent,
		SessionID: "acp-session", Data: protocol.JSON(map[string]string{"type": "text_delta", "text": "one"}),
	}
	writeFrame(t, host, event)
	cursor := readFrame(t, clientA).Seq
	if got := readFrame(t, clientB); cursor == 0 || got.Seq != cursor {
		t.Fatalf("timeline broadcast: %+v, first sequence %d", got, cursor)
	}
	_ = clientA.Close()
	event.Method = protocol.MethodSessionStatus
	event.Data = protocol.JSON(map[string]string{"status": "running"})
	writeFrame(t, host, event)
	statusChange := readFrame(t, clientB)
	if statusChange.Method != protocol.MethodSessionStatus || statusChange.Seq <= cursor {
		t.Fatalf("session status broadcast: %+v", statusChange)
	}
	event.Method = protocol.MethodTimelineEvent
	event.Data = protocol.JSON(map[string]string{"type": "text_delta", "text": "two"})
	writeFrame(t, host, event)
	last := readFrame(t, clientB)
	if last.Seq <= statusChange.Seq {
		t.Fatalf("timeline order: %+v", last)
	}

	clientA = dial(t, claim.WSURL, claim.DeviceToken, "", "", http.StatusSwitchingProtocols)
	wantPresence(t, clientA, true)
	replay := request("replay", protocol.MethodEventsReplay)
	replay.SessionID = event.SessionID
	replay.Data = protocol.JSON(protocol.ReplayRequest{AfterSeq: cursor})
	writeFrame(t, clientA, replay)
	frame := readFrame(t, clientA)
	var result protocol.ReplayResponse
	if err := json.Unmarshal(frame.Data, &result); err != nil || frame.ID != replay.ID || result.Gap || len(result.Events) != 2 ||
		result.Events[0].Seq != statusChange.Seq || result.Events[1].Seq != last.Seq || result.LatestSeq != last.Seq || result.OldestSeq != statusChange.Seq {
		t.Fatalf("reconnect replay: %+v %+v (%v)", frame, result, err)
	}
	replay.Data = protocol.JSON(protocol.ReplayRequest{})
	writeFrame(t, clientA, replay)
	if err := json.Unmarshal(readFrame(t, clientA).Data, &result); err != nil || !result.Gap || len(result.Events) != 2 {
		t.Fatalf("replay overflow: %+v (%v)", result, err)
	}

	writeFrame(t, clientA, command)
	_ = readFrame(t, host)
	_ = host.Close()
	if got := readFrame(t, clientA); got.ID != command.ID || got.Error == nil || got.Error.Code != protocol.CodeHostOffline {
		t.Fatalf("host disconnect response: %+v", got)
	}
	wantPresence(t, clientA, false)
	wantPresence(t, clientB, false)
	testRequest(t, server, http.MethodPost, "/api/v1/devices/revoke", testHostSecret, testHostID, "",
		protocol.DeviceRevokeRequest{DeviceID: claim.DeviceID}, http.StatusNoContent, nil)
	if _, _, err := clientA.ReadMessage(); err == nil {
		t.Fatal("revocation must close active client sockets")
	}
	testRequest(t, server, http.MethodGet, "/api/v1/hosts", claim.DeviceToken, "", "", nil, http.StatusUnauthorized, nil)
	dial(t, claim.WSURL, claim.DeviceToken, "", "", http.StatusUnauthorized)
}

func TestPairCodeRateLimitKeepsQRClaimsAvailable(t *testing.T) {
	server := startTestServer(t)
	pair := createPair(t, server)
	guess := "999999"
	if guess == pair.PairCode {
		guess = "111111"
	}
	request := protocol.PairClaimRequest{PairCode: guess, DeviceName: "Android"}
	for range 20 {
		testRequest(t, server, http.MethodPost, "/api/v1/pair/claim", "", "", "", request, http.StatusUnauthorized, nil)
	}
	request.PairCode = pair.PairCode
	testRequest(t, server, http.MethodPost, "/api/v1/pair/claim", "", "", "", request, http.StatusTooManyRequests, nil)
	request.PairCode = ""
	request.PairToken = pair.PairToken
	testRequest(t, server, http.MethodPost, "/api/v1/pair/claim", "", "", "", request, http.StatusOK, nil)
}

func TestReplayRingTracksHistoryLoss(t *testing.T) {
	buffer := replayBuffer{frames: make([]retainedFrame, 3)}
	buffer.add(protocol.Envelope{Seq: 100}, 10, 18)
	buffer.add(protocol.Envelope{Seq: 101}, 10, 18)
	if result := buffer.replay(100); result.Gap || len(result.Events) != 1 || result.OldestSeq != 101 || result.LatestSeq != 101 {
		t.Fatalf("byte eviction lost an unread event: %+v", result)
	}
	buffer.add(protocol.Envelope{Seq: 110}, 20, 18)
	if result := buffer.replay(101); !result.Gap || len(result.Events) != 0 || result.OldestSeq != 0 || result.LatestSeq != 110 {
		t.Fatalf("oversized event must create a replay gap: %+v", result)
	}
	buffer.add(protocol.Envelope{Seq: 114}, 10, 18)
	if result := buffer.replay(1000); !result.Gap || len(result.Events) != 1 || result.OldestSeq != 114 {
		t.Fatalf("a stale future cursor must receive retained events: %+v", result)
	}
}
