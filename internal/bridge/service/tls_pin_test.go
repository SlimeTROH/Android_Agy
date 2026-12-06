package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

func TestRelayTLSPinValidation(t *testing.T) {
	valid := "sha256/" + base64.StdEncoding.EncodeToString(make([]byte, sha256.Size))
	for _, bad := range []string{valid[7:], valid + "\n", strings.TrimSuffix(valid, "="), "sha256/AA==", "sha1/" + valid[7:]} {
		if _, err := relayTLSConfig("wss://127.0.0.1/ws/host", bad); err == nil {
			t.Errorf("accepted malformed pin %q", bad)
		}
	}
	if _, err := relayTLSConfig("ws://127.0.0.1/ws/host", valid); err == nil {
		t.Fatal("accepted a pin on a cleartext relay")
	}
	if config, err := relayTLSConfig("wss://127.0.0.1/ws/host", ""); config != nil || err != nil {
		t.Fatalf("unpinned relay must keep default TLS verification: config=%v err=%v", config, err)
	}
}

func TestRelayProxyPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, address string
		pinned        bool
		bypass        bool
	}{
		{name: "unpinned public IPv4", address: "https://203.0.113.42", bypass: true},
		{name: "unpinned IPv6", address: "https://[2001:db8::42]:8787", bypass: true},
		{name: "cleartext LAN IPv4", address: "http://192.168.1.42:8787", bypass: true},
		{name: "pinned domain", address: "https://relay.example.com", pinned: true, bypass: true},
		{name: "unpinned domain", address: "https://relay.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var config *tls.Config
			if tc.pinned {
				config = &tls.Config{MinVersion: tls.VersionTLS12}
			}
			transport := pinnedRelayTransport(config, tc.address)
			defer transport.CloseIdleConnections()
			if (transport.Proxy == nil) != tc.bypass {
				t.Fatalf("REST bypass = %t, want %t", transport.Proxy == nil, tc.bypass)
			}
			host := remoteHost{tlsConfig: config, socketURL: "ws" + strings.TrimPrefix(tc.address, "http") + "/ws/host"}
			dialer := host.dialer()
			if (dialer.Proxy == nil) != tc.bypass {
				t.Fatalf("WebSocket bypass = %t, want %t", dialer.Proxy == nil, tc.bypass)
			}
		})
	}
}

func TestRelayTLSPinHTTPSAndWSS(t *testing.T) {
	for _, tc := range []struct {
		name      string
		wrongPin  bool
		wrongHost bool
		expired   bool
		wantError string
	}{
		{name: "matching pin"},
		{name: "wrong pin", wrongPin: true, wantError: "SPKI pin mismatch"},
		{name: "wrong IP SAN", wrongHost: true, wantError: "hostname verification"},
		{name: "expired leaf", expired: true, wantError: "outside its validity period"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, pin := pinnedTestServer(t, tc.wrongHost, tc.expired, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/ws/host" {
					upgrade := websocket.Upgrader{}
					conn, err := upgrade.Upgrade(w, r, nil)
					if err != nil {
						t.Errorf("relay test upgrade: %v", err)
						return
					}
					defer conn.Close()
					if err := conn.WriteMessage(websocket.TextMessage, []byte("WSS")); err != nil {
						t.Errorf("write relay test frame: %v", err)
					}
					return
				}
				_, _ = io.WriteString(w, "HTTPS")
			}))
			if tc.wrongPin {
				digest, err := base64.StdEncoding.DecodeString(pin[7:])
				if err != nil {
					t.Fatal(err)
				}
				digest[0] ^= 1
				pin = "sha256/" + base64.StdEncoding.EncodeToString(digest)
			}
			socketURL := "wss" + strings.TrimPrefix(server.URL, "https") + "/ws/host"
			config, err := relayTLSConfig(socketURL, pin)
			if err != nil {
				t.Fatal(err)
			}
			transport := pinnedRelayTransport(config, server.URL)
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
			resp, err := client.Get(server.URL)
			if resp != nil {
				defer resp.Body.Close()
			}
			assertRelayTLSError(t, "HTTPS", err, tc.wantError)
			if err == nil {
				body, readErr := io.ReadAll(resp.Body)
				if readErr != nil || string(body) != "HTTPS" || resp.TLS.Version != tls.VersionTLS13 || resp.TLS.NegotiatedProtocol != "h2" {
					t.Fatalf("unexpected HTTPS response: %q, TLS version %x, ALPN %q, error %v",
						body, resp.TLS.Version, resp.TLS.NegotiatedProtocol, readErr)
				}
			}
			if transport.TLSClientConfig == config || len(config.NextProtos) != 0 {
				t.Fatalf("HTTPS transport shared or changed the input TLS config, ALPN %v", config.NextProtos)
			}
			host := remoteHost{socketURL: socketURL, tlsConfig: config}
			dialer := host.dialer()
			dialer.HandshakeTimeout = 3 * time.Second
			conn, upgrade, err := dialer.Dial(socketURL, nil)
			if upgrade != nil && upgrade.Body != nil {
				defer upgrade.Body.Close()
			}
			assertRelayTLSError(t, "WSS", err, tc.wantError)
			if err == nil {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				_, body, readErr := conn.ReadMessage()
				state := conn.UnderlyingConn().(*tls.Conn).ConnectionState()
				if readErr != nil || string(body) != "WSS" || state.Version != tls.VersionTLS13 || state.NegotiatedProtocol != "http/1.1" {
					t.Fatalf("unexpected WSS response: %q, TLS version %x, ALPN %q, error %v",
						body, state.Version, state.NegotiatedProtocol, readErr)
				}
			}
		})
	}
}

func assertRelayTLSError(t *testing.T, connection string, err error, wantError string) {
	t.Helper()
	if wantError == "" {
		if err != nil {
			t.Fatalf("matching pin rejected over %s: %v", connection, err)
		}
	} else if err == nil || !strings.Contains(err.Error(), wantError) {
		t.Fatalf("%s returned %v, want TLS rejection containing %q", connection, err, wantError)
	}
}

func pinnedTestServer(t *testing.T, wrongHost, expired bool, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	t.Cleanup(server.Close)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ip := server.Listener.Addr().(*net.TCPAddr).IP
	if wrongHost {
		ip = net.IPv4(192, 0, 2, 55)
	}
	now := time.Now()
	end := now.Add(time.Hour)
	if expired {
		end = now.Add(-time.Minute)
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(1), IPAddresses: []net.IP{ip},
		NotBefore: now.Add(-time.Hour), NotAfter: end,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"h2", "http/1.1"},
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}},
	}
	server.StartTLS()
	digest := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return server, "sha256/" + base64.StdEncoding.EncodeToString(digest[:])
}

func TestBridgeUsesPinnedRelayForPairingAndWebSocket(t *testing.T) {
	tlsRequests := make(chan string, 2)
	server, pin := pinnedTestServer(t, false, false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ws/host":
			upgrade := websocket.Upgrader{}
			conn, err := upgrade.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("upgrade bridge connection: %v", err)
				return
			}
			defer conn.Close()
			tlsRequests <- r.URL.Path
			_, _, _ = conn.ReadMessage()
		case "/api/v1/pair/create":
			var request protocol.PairCreateRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode bridge pairing request: %v", err)
				return
			}
			expires := time.Now().Add(time.Minute)
			_ = json.NewEncoder(w).Encode(protocol.PairCreateResponse{
				PairCode: "123456", PairToken: "fixture-pair-token", ExpiresAt: expires,
				QR: protocol.PairingQR{Version: protocol.Version, HostID: request.HostID, PairToken: "fixture-pair-token", ExpiresAt: expires,
					RelayURL: "https://" + r.Host},
			})
			tlsRequests <- r.URL.Path
		default:
			http.NotFound(w, r)
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stateDir, desktopHome := t.TempDir(), t.TempDir()
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, Config{
			Mode: "relay", RelayURL: "wss" + strings.TrimPrefix(server.URL, "https") + "/ws/host",
			RelayTLSPin: pin, StateDir: stateDir, DesktopHome: desktopHome,
		})
	}()
	seen := make(map[string]bool, 2)
	for len(seen) < 2 {
		select {
		case route := <-tlsRequests:
			seen[route] = true
		case err := <-stopped:
			t.Fatalf("bridge exited before both pinned routes connected: %v", err)
		case <-ctx.Done():
			t.Fatalf("bridge did not reach both pinned routes: %v", seen)
		}
	}
	cancel()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("stop pinned bridge: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out stopping the pinned bridge")
	}
}
