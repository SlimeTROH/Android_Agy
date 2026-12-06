package relay

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/pkg/protocol"
)

const maxJSONBody = 8 << 10

type claimLimit struct {
	count int
	reset time.Time
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "mode": s.config.Mode, "openEnrollment": s.config.OpenEnrollment, "e2eeSupported": true,
	})
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) {
	device, err := s.config.Store.AuthenticateDevice(bearerToken(r))
	if err != nil {
		writeError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "invalid device token")
		return
	}
	s.mu.Lock()
	info := s.hostInfoLocked(device.HostID)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, protocol.HostsList{Hosts: []protocol.HostInfo{info}})
}

func (s *Server) createPairing(w http.ResponseWriter, r *http.Request) {
	var request protocol.PairCreateRequest
	if !readJSON(w, r, &request) {
		return
	}
	id := r.Header.Get(protocol.HeaderHostID)
	if id != "" && id != request.HostID {
		writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, "host ID differs from the request header")
		return
	}
	host, err := s.authenticateHost(r, request.HostID, request.HostName)
	if err != nil {
		writeHostAuthError(w, err)
		return
	}
	pairing, err := s.config.Store.CreatePairing(host.ID)
	if err != nil {
		writeInternalError(w, "create pairing", err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.PairCreateResponse{
		PairCode: pairing.Code, PairToken: pairing.Token, ExpiresAt: pairing.ExpiresAt,
		QR: protocol.PairingQR{
			Version: protocol.Version, RelayURL: s.publicURL, PairToken: pairing.Token,
			HostID: host.ID, HostName: host.Name, ExpiresAt: pairing.ExpiresAt,
		},
	})
}

func (s *Server) claimPairing(w http.ResponseWriter, r *http.Request) {
	var request protocol.PairClaimRequest
	if !readJSON(w, r, &request) {
		return
	}
	if request.PairToken == "" && !s.allowCodeClaim(r.RemoteAddr) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, protocol.CodeRateLimited, "too many pairing code attempts")
		return
	}
	device, token, err := s.config.Store.ClaimPairing(request.PairCode, request.PairToken, request.DeviceName)
	switch {
	case errors.Is(err, auth.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, "device name and pairing credential are required")
	case errors.Is(err, auth.ErrInvalidPair):
		writeError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "invalid or expired pairing credential")
	case err != nil:
		writeInternalError(w, "claim pairing", err)
	default:
		writeJSON(w, http.StatusOK, protocol.PairClaimResponse{
			DeviceToken: token, DeviceID: device.ID, HostID: device.HostID,
			WSURL: s.clientURL, ExpiresAt: device.ExpiresAt,
		})
	}
}

func (s *Server) allowCodeClaim(address string) bool {
	const perPeerLimit, globalLimit = 20, 120
	peerIP, _, err := net.SplitHostPort(address)
	if err != nil {
		peerIP = address
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	designated := [2]string{peerIP, "*"}
	limits := [2]int{perPeerLimit, globalLimit}
	for index, key := range designated {
		limit := s.claimLimits[key]
		if now.Before(limit.reset) && limit.count >= limits[index] {
			return false
		}
	}
	for _, key := range designated {
		limit := s.claimLimits[key]
		if !now.Before(limit.reset) {
			limit = claimLimit{reset: now.Add(time.Minute)}
		}
		limit.count++
		s.claimLimits[key] = limit
	}
	return true
}

func (s *Server) revokeDevice(w http.ResponseWriter, r *http.Request) {
	var request protocol.DeviceRevokeRequest
	if !readJSON(w, r, &request) {
		return
	}
	if request.DeviceID == "" {
		writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, "device ID is required")
		return
	}
	id := r.Header.Get(protocol.HeaderHostID)
	host, err := s.config.Store.AuthenticateHost(id, "", bearerToken(r), false)
	if err != nil {
		writeHostAuthError(w, err)
		return
	}
	if err := s.config.Store.RevokeDevice(host.ID, request.DeviceID); err != nil {
		if errors.Is(err, auth.ErrDeviceGone) {
			writeError(w, http.StatusNotFound, protocol.CodeNotFound, "device not found")
		} else {
			writeInternalError(w, "revoke device", err)
		}
		return
	}
	s.mu.Lock()
	for client := range s.clients {
		if client.deviceID == request.DeviceID {
			client.close()
		}
	}
	s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func bearerToken(r *http.Request) string {
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody))
	if err := decoder.Decode(dst); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, "invalid JSON request body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	writeJSON(w, status, struct {
		Error protocol.WireError `json:"error"`
	}{Error: protocol.WireError{Code: code, Message: message}})
}

func writeHostAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "invalid host credential or enrollment key")
	case errors.Is(err, auth.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, protocol.CodeBadRequest, "invalid host ID or name")
	case errors.Is(err, errEnrollmentRate):
		w.Header().Set("Retry-After", "3600")
		writeError(w, http.StatusTooManyRequests, protocol.CodeRateLimited, err.Error())
	case errors.Is(err, auth.ErrHostCapacity):
		writeError(w, http.StatusServiceUnavailable, protocol.CodeBusy, err.Error())
	default:
		writeInternalError(w, "authenticate host", err)
	}
}

func writeInternalError(w http.ResponseWriter, operation string, err error) {
	slog.Error("relay request failed", "operation", operation, "error", err)
	writeError(w, http.StatusInternalServerError, protocol.CodeInternal, "relay storage request failed")
}
