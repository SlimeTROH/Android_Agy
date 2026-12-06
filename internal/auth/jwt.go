package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
)

const (
	deviceAudience = "androidagy-mobile"
	jwtHeader      = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9" // {"alg":"HS256","typ":"JWT"}
)

type deviceClaims struct {
	Audience  string `json:"aud"`
	Subject   string `json:"sub"`
	HostID    string `json:"hostId"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

func (s *Store) sign(device Device) string {
	payload, _ := json.Marshal(deviceClaims{
		Audience: deviceAudience, Subject: device.ID, HostID: device.HostID,
		IssuedAt: device.CreatedAt.Unix(), ExpiresAt: device.ExpiresAt.Unix(),
	})
	input := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(payload)
	return input + "." + base64.RawURLEncoding.EncodeToString(s.signature(input))
}

func (s *Store) signature(input string) []byte {
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte(input))
	return mac.Sum(nil)
}

func (s *Store) AuthenticateDevice(token string) (Device, error) {
	if len(token) > 4096 {
		return Device{}, ErrUnauthorized
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != jwtHeader {
		return Device{}, ErrUnauthorized
	}
	provided, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || !hmac.Equal(provided, s.signature(parts[0]+"."+parts[1])) {
		return Device{}, ErrUnauthorized
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	var claims deviceClaims
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Audience != deviceAudience {
		return Device{}, ErrUnauthorized
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	device, exists := s.state.Devices[claims.Subject]
	now := s.now()
	if !exists || device.RevokedAt != nil || !now.Before(device.ExpiresAt) || now.Before(device.CreatedAt) ||
		claims.HostID != device.HostID || claims.ExpiresAt != device.ExpiresAt.Unix() || claims.IssuedAt != device.CreatedAt.Unix() {
		return Device{}, ErrUnauthorized
	}
	return device, nil
}
