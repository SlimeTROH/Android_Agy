package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/service"
	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

func TestSelfSignedRelayTLS(t *testing.T) {
	options := relayOptions{
		stateDir: t.TempDir(), publicURL: "https://203.0.113.42:9443/",
		selfSigned: true, sans: "Relay.Example, 2001:db8::42,relay.example", autoEnrollment: true,
	}
	startedAt := time.Now()
	settings, err := prepareRelay(options)
	if err != nil {
		t.Fatal(err)
	}
	leaf := settings.certificate.Leaf
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() || !bytes.Equal(leaf.RawIssuer, leaf.RawSubject) {
		t.Fatal("expected a self-signed ECDSA P-256 leaf")
	}
	if err := leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature); err != nil {
		t.Fatal(err)
	}
	if leaf.NotBefore.After(startedAt) || leaf.NotAfter.Before(startedAt.AddDate(10, 0, 0).Add(-time.Second)) {
		t.Fatalf("unexpected certificate validity %s to %s", leaf.NotBefore, leaf.NotAfter)
	}
	for _, name := range []string{"203.0.113.42", "relay.example", "2001:db8::42"} {
		if err := leaf.VerifyHostname(name); err != nil {
			t.Fatal(err)
		}
	}
	if len(leaf.DNSNames) != 1 || len(leaf.IPAddresses) != 2 {
		t.Fatalf("unexpected SANs %v %v", leaf.DNSNames, leaf.IPAddresses)
	}
	restarted, err := prepareRelay(options)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	expected := "sha256/" + base64.StdEncoding.EncodeToString(digest[:])
	pinPath := filepath.Join(options.stateDir, "tls", "pin.txt")
	pin, err := os.ReadFile(pinPath)
	if err != nil {
		t.Fatal(err)
	}
	if settings.TLSPin != expected || restarted.TLSPin != expected || strings.TrimSpace(string(pin)) != expected ||
		!bytes.Equal(leaf.Raw, restarted.certificate.Leaf.Raw) {
		t.Fatal("certificate or SPKI pin changed on restart")
	}
	if settings.PublicURL != "https://203.0.113.42:9443" || settings.RelayWS != "wss://203.0.113.42:9443/ws/host" {
		t.Fatalf("unexpected advertised addresses %s %s", settings.PublicURL, settings.RelayWS)
	}
	for _, path := range []string{pinPath, filepath.Join(options.stateDir, "tls", "relay.key"), filepath.Join(options.stateDir, "tls", "relay.crt")} {
		assertPrivateFile(t, path)
	}
	options.sans += ",new.example"
	updated, err := prepareRelay(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := updated.certificate.Leaf.VerifyHostname("new.example"); err != nil {
		t.Fatal(err)
	}
	if updated.TLSPin != expected {
		t.Fatal("reissuing for another SAN should retain the persisted key")
	}
}

func TestRelayTLSProvidedCertificate(t *testing.T) {
	stateDir := t.TempDir()
	keyPairDir := t.TempDir()
	names := []string{"relay.example"}
	original, err := selfSignedCertificate(keyPairDir, names, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	options := relayOptions{
		stateDir: stateDir, publicURL: "https://relay.example", autoEnrollment: true,
		certPath: filepath.Join(keyPairDir, "relay.crt"), keyPath: filepath.Join(keyPairDir, "relay.key"),
	}
	settings, err := prepareRelay(options)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(settings.certificate.Leaf.Raw, original.Leaf.Raw) || settings.TLSPin == "" {
		t.Fatal("supplied certificate was not selected and pinned")
	}
	checks := []struct {
		name   string
		change func(*relayOptions)
	}{
		{"mixed sources", func(o *relayOptions) { o.selfSigned = true }},
		{"incomplete pair", func(o *relayOptions) { o.keyPath = "" }},
		{"cleartext advertising", func(o *relayOptions) { o.publicURL = "http://relay.example" }},
		{"host mismatch", func(o *relayOptions) { o.publicURL = "https://other.example" }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			bad := options
			check.change(&bad)
			if _, err := prepareRelay(bad); err == nil {
				t.Fatal("accepted invalid TLS configuration")
			}
		})
	}
	// A separately terminated HTTPS endpoint remains compatible with a cleartext relay.
	options.certPath, options.keyPath = "", ""
	proxied, err := prepareRelay(options)
	if err != nil {
		t.Fatal(err)
	}
	if proxied.certificate != nil || proxied.TLSPin != "" || proxied.RelayWS != "wss://relay.example/ws/host" {
		t.Fatal("reverse-proxy mode should continue to advertise WSS without native TLS")
	}
}

func TestAutoEnrollmentKey(t *testing.T) {
	options := relayOptions{stateDir: t.TempDir(), autoEnrollment: true}
	first, err := relayEnrollmentKey(options)
	if err != nil {
		t.Fatal(err)
	}
	random, err := base64.RawURLEncoding.DecodeString(first)
	if err != nil || len(random) != 32 {
		t.Fatal("automatically generated enrollment key should encode 32 random bytes")
	}
	path := filepath.Join(options.stateDir, "enrollment.key")
	persisted, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(persisted)) != first {
		t.Fatalf("could not read persisted enrollment key: %v", err)
	}
	assertPrivateFile(t, path)
	second, err := relayEnrollmentKey(options)
	if err != nil || first != second {
		t.Fatal("restart should reuse the enrollment key")
	}
	options.enrollment = strings.Repeat("x", 32)
	explicit, err := relayEnrollmentKey(options)
	if err != nil || explicit != options.enrollment {
		t.Fatal("explicit key should take precedence")
	}
	options.enrollment = ""
	if afterOverride, err := relayEnrollmentKey(options); err != nil || afterOverride != first {
		t.Fatal("explicit key should leave the automatic key unchanged")
	}
}

func TestRelayTLSNativeHTTPSAndWebSockets(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	stateDir := t.TempDir()
	configPath := filepath.Join(t.TempDir(), ".androidagy", "vps.json")
	ctx, cancel := context.WithCancel(context.Background())
	relayDone := make(chan error, 1)
	origin := "https://" + listener.Addr().String()
	go func() {
		relayDone <- run(ctx, listener, relayOptions{
			stateDir: stateDir, publicURL: origin, selfSigned: true, autoEnrollment: true, configPath: configPath,
		})
	}()
	t.Cleanup(func() { stopTestServer(t, cancel, relayDone) })
	var settings relaySettings
	waitFor(t, func() bool {
		data, err := os.ReadFile(configPath)
		return err == nil && json.Unmarshal(data, &settings) == nil
	})
	assertPrivateFile(t, configPath)
	if settings.PublicURL != origin || settings.RelayWS != "wss://"+listener.Addr().String()+"/ws/host" ||
		settings.TLSPin == "" || len(settings.EnrollmentKey) < 32 {
		t.Fatal("exported bridge configuration is incomplete")
	}
	certificate, err := os.ReadFile(filepath.Join(stateDir, "tls", "relay.crt"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificate) {
		t.Fatal("could not trust test relay certificate")
	}
	tlsClient := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}
	transport := &http.Transport{TLSClientConfig: tlsClient.Clone(), ForceAttemptHTTP2: true}
	t.Cleanup(transport.CloseIdleConnections)
	httpClient := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	response, err := httpClient.Get(origin + "/api/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	var health map[string]string
	decodeErr := json.NewDecoder(response.Body).Decode(&health)
	response.Body.Close()
	if decodeErr != nil || response.StatusCode != http.StatusOK || health["status"] != "ok" ||
		response.TLS.Version != tls.VersionTLS13 || response.ProtoMajor != 2 || response.TLS.NegotiatedProtocol != "h2" {
		t.Fatalf("expected TLS 1.3 HTTPS via h2, got status %d protocol %s: %v", response.StatusCode, response.Proto, decodeErr)
	}
	h1Transport := &http.Transport{TLSClientConfig: tlsClient.Clone()}
	t.Cleanup(h1Transport.CloseIdleConnections)
	h1Client := &http.Client{Transport: h1Transport, Timeout: 3 * time.Second}
	h1, err := h1Client.Get(origin + "/api/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	h1.Body.Close()
	if h1.StatusCode != http.StatusOK || h1.ProtoMajor != 1 {
		t.Fatalf("expected HTTPS via HTTP/1.1, got %d %s", h1.StatusCode, h1.Proto)
	}

	// The Bridge uses the same production SPKI verifier for its WSS host
	// registration and the HTTPS request that creates the pairing QR.
	expected := settings.TLSPin
	wrongDigest := make([]byte, sha256.Size)
	wrongPin := "sha256/" + base64.StdEncoding.EncodeToString(wrongDigest)
	wrongStatusURL, wrongErrors := startTestBridge(t, settings, wrongPin)
	timeout := time.After(6 * time.Second)
	for {
		select {
		case line := <-wrongErrors:
			if strings.Contains(line, "Host WebSocket:") && strings.Contains(line, "relay TLS SPKI pin mismatch") {
				goto pinRejected
			}
		case <-timeout:
			t.Fatal("bridge did not reject the incorrect SPKI pin")
		}
	}
pinRejected:
	wrong, err := readBridgeStatus(wrongStatusURL)
	if err != nil || wrong.Connected {
		t.Fatalf("incorrectly pinned Bridge should remain disconnected: %v", err)
	}
	statusURL, _ := startTestBridge(t, settings, expected)
	var pairing bridgeTestStatus
	waitFor(t, func() bool {
		pairing, err = readBridgeStatus(statusURL)
		return err == nil && pairing.Connected && pairing.QR != nil && pairing.QR.PairToken != ""
	})
	if pairing.QR.TLSPin != expected || pairing.QR.RelayURL != origin {
		t.Fatal("bridge pairing QR must carry the native relay pin and HTTPS URL")
	}
	body, err := json.Marshal(protocol.PairClaimRequest{PairToken: pairing.QR.PairToken, DeviceName: "Native TLS test"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := httpClient.Post(origin+"/api/v1/pair/claim", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var paired protocol.PairClaimResponse
	decodeErr = json.NewDecoder(claim.Body).Decode(&paired)
	claim.Body.Close()
	if decodeErr != nil || claim.StatusCode != http.StatusOK || paired.DeviceToken == "" ||
		paired.WSURL != "wss://"+listener.Addr().String()+"/ws/client" {
		t.Fatalf("pair claim failed: status %d, error %v", claim.StatusCode, decodeErr)
	}
	dialer := websocket.Dialer{TLSClientConfig: tlsClient.Clone(), HandshakeTimeout: 3 * time.Second}
	dialer.TLSClientConfig.NextProtos = []string{"http/1.1"}
	ws, wsResponse, err := dialer.Dial(paired.WSURL, http.Header{"Authorization": []string{"Bearer " + paired.DeviceToken}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	if wsResponse.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("client websocket returned status %d", wsResponse.StatusCode)
	}
	if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	key, err := e2ee.ParseKey(pairing.QR.E2EEKey)
	if err != nil {
		t.Fatal(err)
	}
	const requestID = "native-tls-status"
	request, err := e2ee.SealFrame(key, paired.HostID, protocol.TypeRequest,
		protocol.EncryptedInner{Method: protocol.MethodHostStatus, Dir: e2ee.ClientToHost, ReqID: requestID})
	if err != nil {
		t.Fatal(err)
	}
	request.ID = requestID
	if err := ws.WriteJSON(request); err != nil {
		t.Fatal(err)
	}
	for {
		var frame protocol.Envelope
		if err := ws.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if frame.ID == request.ID {
			inner, err := e2ee.OpenFrame(key, frame, requestID)
			if frame.Type != protocol.TypeResponse || err != nil || inner.Error != nil || inner.Method != protocol.MethodHostStatus {
				t.Fatalf("unexpected response %s: %v", frame.Type, frame.Error)
			}
			break
		}
	}
}

type bridgeTestStatus struct {
	Connected bool                `json:"connected"`
	QR        *protocol.PairingQR `json:"qrPayload"`
}

type channelOutput chan string

func (out channelOutput) Write(data []byte) (int, error) {
	select {
	case out <- string(data):
	default:
	}
	return len(data), nil
}

func startTestBridge(t *testing.T, settings relaySettings, pin string) (string, <-chan string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	out, diagnostics := make(channelOutput, 16), make(channelOutput, 16)
	done := make(chan error, 1)
	dir := t.TempDir()
	go func() {
		done <- service.Run(ctx, service.Config{
			Mode: "relay", RelayURL: settings.RelayWS, RelayTLSPin: pin,
			EnrollmentKey: settings.EnrollmentKey, StateDir: filepath.Join(dir, "state"),
			DesktopHome: filepath.Join(dir, "desktop"), ACPHome: filepath.Join(dir, "acp"),
			ACPCommand: filepath.Join(dir, "agy-test"), Workspaces: []string{dir},
			Name: "Native TLS Bridge test", Output: out, ErrorOutput: diagnostics,
		})
	}()
	t.Cleanup(func() { stopTestServer(t, cancel, done) })
	timeout := time.After(6 * time.Second)
	for {
		select {
		case line := <-out:
			if address, found := strings.CutPrefix(strings.TrimSpace(line), "Pairing page "); found {
				pairURL, err := url.Parse(address)
				if err != nil {
					t.Fatal(err)
				}
				pairURL.Path = "/api/status"
				return pairURL.String(), diagnostics
			}
		case err := <-done:
			cancel()
			done <- err
			t.Fatalf("bridge stopped before pairing: %v", err)
		case <-timeout:
			t.Fatal("bridge pairing server did not start")
		}
	}
}

func readBridgeStatus(endpoint string) (bridgeTestStatus, error) {
	var status bridgeTestStatus
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(endpoint)
	if err != nil {
		return status, err
	}
	defer resp.Body.Close()
	return status, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&status)
}

func stopTestServer(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("server stopped with error: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Error("server did not shut down after cancellation")
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("condition timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func assertPrivateFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("%s has permissions %v, want 0600", filepath.Base(path), info.Mode().Perm())
	}
}
