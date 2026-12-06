package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	PairingTTL = 5 * time.Minute
	DeviceTTL  = 365 * 24 * time.Hour
)

var (
	ErrUnauthorized = errors.New("invalid credential")
	ErrHostCapacity = errors.New("relay host limit reached")
	ErrInvalidInput = errors.New("invalid authentication input")
	ErrInvalidPair  = errors.New("invalid or expired pairing credential")
	ErrDeviceGone   = errors.New("device not found")
)

type Host struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

type hostRecord struct {
	Host
	SecretHash [sha256.Size]byte `json:"secretHash"`
}

type Device struct {
	ID        string     `json:"id"`
	HostID    string     `json:"hostId"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

type Pairing struct {
	Code      string
	Token     string
	ExpiresAt time.Time
}

type pendingPair struct {
	hostID    string
	code      string
	tokenHash [sha256.Size]byte
	expiresAt time.Time
}

type diskState struct {
	Version    int                   `json:"version"`
	SigningKey []byte                `json:"signingKey,omitempty"`
	Hosts      map[string]hostRecord `json:"hosts"`
	Devices    map[string]Device     `json:"devices"`
}

// Store owns a single JSON file. Only one process should open it for writing.
type Store struct {
	mu         sync.Mutex
	path       string
	state      diskState
	signingKey []byte
	pairings   map[string]pendingPair
	now        func() time.Time
}

// Open loads the store. An empty signing key uses a random key persisted with the store.
func Open(path string, signingKey []byte) (*Store, error) {
	if path == "" {
		return nil, errors.New("authentication store path is required")
	}
	if len(signingKey) != 0 && len(signingKey) < 32 {
		return nil, errors.New("device signing key must contain at least 32 bytes")
	}
	store := &Store{path: path, now: time.Now, pairings: make(map[string]pendingPair)}
	data, err := os.ReadFile(path)
	mustSave := errors.Is(err, os.ErrNotExist)
	switch {
	case mustSave:
		store.state.Version = 1
	case err != nil:
		return nil, fmt.Errorf("read authentication store: %w", err)
	default:
		if err := json.Unmarshal(data, &store.state); err != nil {
			return nil, fmt.Errorf("decode authentication store: %w", err)
		}
		if store.state.Version != 1 {
			return nil, fmt.Errorf("unsupported authentication store version %d", store.state.Version)
		}
	}
	if store.state.Hosts == nil {
		store.state.Hosts = make(map[string]hostRecord)
	}
	if store.state.Devices == nil {
		store.state.Devices = make(map[string]Device)
	}
	if len(signingKey) == 0 {
		if len(store.state.SigningKey) == 0 {
			store.state.SigningKey = make([]byte, 32)
			if _, err := rand.Read(store.state.SigningKey); err != nil {
				return nil, fmt.Errorf("generate device signing key: %w", err)
			}
			mustSave = true
		}
		signingKey = store.state.SigningKey
		if len(signingKey) < 32 {
			return nil, errors.New("invalid persisted device signing key")
		}
	}
	store.signingKey = append([]byte(nil), signingKey...)
	if mustSave {
		if err := store.save(); err != nil {
			return nil, err
		}
	}
	return store, nil
}

func NewSecret() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func validHostID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("-_.", char)) {
			return false
		}
	}
	return true
}

func validName(name string) bool {
	return len(name) > 0 && len(name) <= 512 && strings.IndexFunc(name, unicode.IsControl) == -1
}

// AuthenticateHost enrolls an unknown host only when enrollment was authorized by the caller.
func (s *Store) AuthenticateHost(id, name, secret string, enroll bool, maxHosts ...int) (Host, error) {
	name = strings.TrimSpace(name)
	if !validHostID(id) || name != "" && !validName(name) {
		return Host{}, ErrInvalidInput
	}
	if len(secret) < 32 || len(secret) > 512 {
		return Host{}, ErrUnauthorized
	}
	secretHash := sha256.Sum256([]byte(secret))
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.state.Hosts[id]
	if exists {
		if subtle.ConstantTimeCompare(secretHash[:], old.SecretHash[:]) != 1 {
			return Host{}, ErrUnauthorized
		}
		if name == "" || name == old.Name {
			return old.Host, nil
		}
	} else if !enroll {
		return Host{}, ErrUnauthorized
	} else if len(maxHosts) > 0 && len(s.state.Hosts) >= maxHosts[0] {
		return Host{}, ErrHostCapacity
	}
	next := old
	if !exists {
		if name == "" {
			name = id
		}
		next = hostRecord{Host: Host{ID: id, CreatedAt: s.now().UTC()}, SecretHash: secretHash}
	}
	next.Name = name
	s.state.Hosts[id] = next
	if err := s.save(); err != nil {
		if exists {
			s.state.Hosts[id] = old
		} else {
			delete(s.state.Hosts, id)
		}
		return Host{}, err
	}
	return next.Host, nil
}

func (s *Store) Host(id string) (Host, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.state.Hosts[id]
	return record.Host, exists
}

func (s *Store) CreatePairing(hostID string) (Pairing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.state.Hosts[hostID]; !exists {
		return Pairing{}, ErrUnauthorized
	}
	now := s.now().UTC()
	for code, pairing := range s.pairings {
		if !now.Before(pairing.expiresAt) {
			delete(s.pairings, code)
		}
	}
	token, err := NewSecret()
	if err != nil {
		return Pairing{}, err
	}
	var code string
	for range 32 {
		number, err := rand.Int(rand.Reader, big.NewInt(1000000))
		if err != nil {
			return Pairing{}, err
		}
		candidate := fmt.Sprintf("%06d", number.Int64())
		if _, used := s.pairings[candidate]; !used {
			code = candidate
			break
		}
	}
	if code == "" {
		return Pairing{}, errors.New("no pairing code available")
	}
	for oldCode, pairing := range s.pairings {
		if pairing.hostID == hostID {
			delete(s.pairings, oldCode)
		}
	}
	expiresAt := now.Add(PairingTTL)
	s.pairings[code] = pendingPair{hostID: hostID, code: code, tokenHash: sha256.Sum256([]byte(token)), expiresAt: expiresAt}
	return Pairing{Code: code, Token: token, ExpiresAt: expiresAt}, nil
}

func (s *Store) ClaimPairing(code, token, deviceName string) (Device, string, error) {
	deviceName = strings.TrimSpace(deviceName)
	if !validName(deviceName) || len(token) > 128 || len(code) > 6 || code == "" && token == "" {
		return Device{}, "", ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var pair pendingPair
	var found bool
	if code != "" {
		pair, found = s.pairings[code]
	}
	if token != "" {
		hash := sha256.Sum256([]byte(token))
		if code == "" {
			for _, candidate := range s.pairings {
				if subtle.ConstantTimeCompare(candidate.tokenHash[:], hash[:]) == 1 {
					pair, found = candidate, true
					break
				}
			}
		} else if subtle.ConstantTimeCompare(pair.tokenHash[:], hash[:]) != 1 {
			found = false
		}
	}
	now := s.now().UTC()
	if !found || !now.Before(pair.expiresAt) {
		return Device{}, "", ErrInvalidPair
	}
	deviceID, err := NewSecret()
	if err != nil {
		return Device{}, "", err
	}
	issued := now.Truncate(time.Second)
	device := Device{ID: deviceID, HostID: pair.hostID, Name: deviceName, CreatedAt: issued, ExpiresAt: issued.Add(DeviceTTL)}
	s.state.Devices[device.ID] = device
	if err := s.save(); err != nil {
		delete(s.state.Devices, device.ID)
		return Device{}, "", err
	}
	delete(s.pairings, pair.code)
	return device, s.sign(device), nil
}

func (s *Store) RevokeDevice(hostID, deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	device, exists := s.state.Devices[deviceID]
	if !exists || device.HostID != hostID {
		return ErrDeviceGone
	}
	if device.RevokedAt != nil {
		return nil
	}
	previous := device
	now := s.now().UTC()
	device.RevokedAt = &now
	s.state.Devices[deviceID] = device
	if err := s.save(); err != nil {
		s.state.Devices[deviceID] = previous
		return err
	}
	return nil
}

func (s *Store) save() error {
	directory := filepath.Dir(s.path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return fmt.Errorf("create authentication store directory: %w", err)
	}
	file, err := os.CreateTemp(directory, ".auth-*.json")
	if err != nil {
		return fmt.Errorf("create temporary authentication store: %w", err)
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(s.state)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write authentication store: %w", err)
	}
	if err := os.Rename(file.Name(), s.path); err != nil {
		return fmt.Errorf("replace authentication store: %w", err)
	}
	return nil
}
