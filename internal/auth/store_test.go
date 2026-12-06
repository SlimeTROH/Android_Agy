package auth

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testHostSecret = "host-secret-with-at-least-32-characters"

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	store, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AuthenticateHost("desktop-1", "Desktop 桌面", testHostSecret, true); err != nil {
		t.Fatal(err)
	}
	return store, path
}

func createTestPairing(t *testing.T, store *Store) Pairing {
	t.Helper()
	pair, err := store.CreatePairing("desktop-1")
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

func TestStorePersistsHostDeviceAndRevocation(t *testing.T) {
	store, path := openTestStore(t)
	if _, err := store.AuthenticateHost("unknown", "Unknown", testHostSecret, false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unknown host without enrollment: %v", err)
	}
	if _, err := store.AuthenticateHost("desktop-1", "Hijacked", strings.Repeat("x", 32), true); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("host impersonation with enrollment: %v", err)
	}
	pairing := createTestPairing(t, store)
	device, token, err := store.ClaimPairing("", pairing.Token, "手机")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.AuthenticateDevice(token); err != nil || got.ID != device.ID || got.HostID != "desktop-1" || got.Name != "手机" {
		t.Fatalf("valid token: %+v, %v", got, err)
	}
	if _, err := store.AuthenticateDevice(token + "x"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("tampered token: %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(saved, []byte(testHostSecret)) || bytes.Contains(saved, []byte(pairing.Token)) || bytes.Contains(saved, []byte(token)) {
		t.Fatal("store contains a plaintext host, pairing, or device token")
	}
	reopened, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host, err := reopened.AuthenticateHost("desktop-1", "", testHostSecret, false); err != nil || host.Name != "Desktop 桌面" {
		t.Fatalf("persisted host: %+v, %v", host, err)
	}
	if _, err := reopened.AuthenticateDevice(token); err != nil {
		t.Fatalf("token did not survive restart: %v", err)
	}
	if err := reopened.RevokeDevice("wrong-host", device.ID); !errors.Is(err, ErrDeviceGone) {
		t.Fatalf("cross-host revoke: %v", err)
	}
	if err := reopened.RevokeDevice(device.HostID, device.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.AuthenticateDevice(token); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked token: %v", err)
	}
	afterRevoke, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := afterRevoke.AuthenticateDevice(token); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revocation did not survive restart: %v", err)
	}
}

func TestPairingExpiryRotationAndDeviceExpiry(t *testing.T) {
	store, _ := openTestStore(t)
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	first := createTestPairing(t, store)
	if len(first.Code) != 6 || strings.Trim(first.Code, "0123456789") != "" || !first.ExpiresAt.Equal(now.Add(PairingTTL)) {
		t.Fatalf("invalid code or expiry: %+v", first)
	}
	second := createTestPairing(t, store)
	if _, _, err := store.ClaimPairing(first.Code, "", "Phone"); !errors.Is(err, ErrInvalidPair) {
		t.Fatalf("superseded code: %v", err)
	}
	if _, _, err := store.ClaimPairing(second.Code, first.Token, "Phone"); !errors.Is(err, ErrInvalidPair) {
		t.Fatalf("a valid code and wrong token must fail: %v", err)
	}
	now = second.ExpiresAt
	if _, _, err := store.ClaimPairing("", second.Token, "Phone"); !errors.Is(err, ErrInvalidPair) {
		t.Fatalf("expired token: %v", err)
	}
	third := createTestPairing(t, store)
	device, jwt, err := store.ClaimPairing(third.Code, "", "Phone")
	if err != nil {
		t.Fatal(err)
	}
	if !device.ExpiresAt.Equal(now.Add(DeviceTTL)) {
		t.Fatalf("device expires at %s, issued at %s", device.ExpiresAt, now)
	}
	now = device.ExpiresAt
	if _, err := store.AuthenticateDevice(jwt); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired JWT: %v", err)
	}
}

func TestConcurrentPairClaimSucceedsOnce(t *testing.T) {
	store, _ := openTestStore(t)
	pair := createTestPairing(t, store)
	var group sync.WaitGroup
	results := make(chan error, 8)
	for range cap(results) {
		group.Add(1)
		go func() {
			defer group.Done()
			_, _, err := store.ClaimPairing(pair.Code, pair.Token, "Phone")
			results <- err
		}()
	}
	group.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrInvalidPair) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful claims = %d, want 1", successes)
	}
}
