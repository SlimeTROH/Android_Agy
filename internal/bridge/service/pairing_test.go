package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestLocalPairStatusAndRotate(t *testing.T) {
	const (
		hostID     = "host-test"
		hostSecret = "private-host-bearer"
		enrollment = "private-host-enrollment-key"
		pin        = "sha256/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	)
	var serial atomic.Int32
	relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/pair/create" {
			t.Errorf("wrong pairing request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+hostSecret || r.Header.Get(protocol.HeaderEnrollmentKey) != enrollment {
			t.Error("relay did not receive the expected pairing credentials")
		}
		next := serial.Add(1)
		expiresAt := time.Now().UTC().Add(5 * time.Minute)
		_ = json.NewEncoder(w).Encode(protocol.PairCreateResponse{
			PairCode:  fmt.Sprintf("%06d", next),
			ExpiresAt: expiresAt,
			QR: protocol.PairingQR{
				Version: protocol.Version, RelayURL: "http://unused.example", HostID: hostID,
				HostName: "Fixture Host", PairToken: fmt.Sprintf("token-%d", next), ExpiresAt: expiresAt,
				TLSPin: "relay-supplied-pin",
			},
		})
	}))
	defer relay.Close()

	socketURL := "wss" + strings.TrimPrefix(relay.URL, "https") + "/ws/host"
	host := &remoteHost{
		id: identity{ID: hostID, Secret: hostSecret}, name: "Fixture Host", enrollmentKey: enrollment,
		restURL: relay.URL, socketURL: socketURL, output: io.Discard, errors: io.Discard,
	}
	host.online.Store(true)
	pairer := newPairing(host, "relay", relay.URL, pin, relay.Client().Transport)
	readStatus := func(method, path string) localPairStatus {
		t.Helper()
		request := httptest.NewRequest(method, "http://127.0.0.1:8788"+path, nil)
		request.RemoteAddr = "127.0.0.1:46000"
		response := httptest.NewRecorder()
		pairer.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s returned HTTP %d: %s", method, path, response.Code, response.Body)
		}
		if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Type") != "application/json" {
			t.Fatal("pairing status should be noncacheable JSON")
		}
		if strings.Contains(response.Body.String(), enrollment) || strings.Contains(response.Body.String(), hostSecret) {
			t.Fatal("pairing status exposed a host credential")
		}
		var status localPairStatus
		if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	initial := readStatus(http.MethodGet, "/api/status")
	if initial.HostID != hostID || initial.HostName != "Fixture Host" || initial.PublicURL != relay.URL ||
		initial.RelayWS != socketURL || !initial.Connected || initial.Mode != "relay" || !initial.TLSPinned || initial.TLSPin != pin {
		t.Fatalf("incorrect bridge status: %+v", initial)
	}
	if initial.QRPayload != nil || initial.PairExpiresAt != nil || initial.PairCode != "" || initial.QRSVGDataURL != "" {
		t.Fatal("uninitialized bridge reported a pairing code")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		pairer.run(ctx)
	}()
	defer func() { cancel(); <-done }()
	previous := readStatus(http.MethodPost, "/api/pair/rotate")
	current := readStatus(http.MethodPost, "/api/pair/rotate")
	if previous.PairCode == "" || current.PairCode == "" || previous.PairCode == current.PairCode ||
		current.QRPayload == nil || previous.QRPayload == nil || previous.QRPayload.PairToken == current.QRPayload.PairToken {
		t.Fatal("rotation did not generate fresh pairing details")
	}
	if current.PairExpiresAt == nil || !current.PairExpiresAt.After(time.Now()) ||
		!current.PairExpiresAt.Equal(current.QRPayload.ExpiresAt) || current.QRPayload.TLSPin != pin || current.QRPayload.RelayURL != relay.URL {
		t.Fatal("pinned QR did not contain the trusted origin, pin, and expiration")
	}
	qrURI, err := url.Parse(current.QRPayload.URI())
	if err != nil || qrURI.Query().Get("tlsPin") != pin {
		t.Fatalf("QR URI lost the configured pin: %v", err)
	}
	const prefix = "data:image/svg+xml;base64,"
	svg, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(current.QRSVGDataURL, prefix))
	if !strings.HasPrefix(current.QRSVGDataURL, prefix) || err != nil || !strings.HasPrefix(string(svg), "<svg ") {
		t.Fatalf("invalid QR SVG data URL: %v", err)
	}
	latest := readStatus(http.MethodGet, "/api/status")
	if latest.PairCode != current.PairCode || latest.QRSVGDataURL != current.QRSVGDataURL {
		t.Fatal("status did not report the newly rotated pair")
	}
}

func TestLocalPairAPIRejectsRemoteAndCrossOriginRequests(t *testing.T) {
	pairer := newPairing(&remoteHost{}, "direct", "http://127.0.0.1:8787", "", nil)
	for _, test := range []struct {
		name, method, path, peer, host, origin, site string
	}{
		{"remote", http.MethodGet, "/api/status", "192.0.2.1:3456", "localhost:8788", "", ""},
		{"rebinding", http.MethodGet, "/api/status", "127.0.0.1:3456", "external.example:8788", "", ""},
		{"cross origin", http.MethodGet, "/api/status", "127.0.0.1:3456", "localhost:8788", "https://external.example", ""},
		{"cross port", http.MethodPost, "/api/pair/rotate", "127.0.0.1:3456", "localhost:8788", "http://localhost:3000", "same-site"},
		{"cross site", http.MethodPost, "/api/pair/rotate", "127.0.0.1:3456", "localhost:8788", "", "cross-site"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "http://"+test.host+test.path, nil)
			request.RemoteAddr = test.peer
			request.Header.Set("Origin", test.origin)
			request.Header.Set("Sec-Fetch-Site", test.site)
			response := httptest.NewRecorder()
			pairer.ServeHTTP(response, request)
			if response.Code != http.StatusForbidden {
				t.Fatalf("received HTTP %d instead of forbidden", response.Code)
			}
		})
	}
}
