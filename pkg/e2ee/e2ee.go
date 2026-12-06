// Package e2ee defines the encrypted payloads shared by Bridge and Android.
package e2ee

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	ClientToHost = "c2h"
	HostToClient = "h2c"
	blobHeader   = "AGYE\x01"
	nonceSize    = 12
)

var encoding = base64.RawURLEncoding.Strict()

func NewKey() (string, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	return encoding.EncodeToString(key), nil
}

func ParseKey(value string) ([]byte, error) {
	key, err := encoding.DecodeString(value)
	if err != nil || len(key) != 32 || encoding.EncodeToString(key) != value {
		return nil, errors.New("expected a 32-byte base64url E2EE key")
	}
	return key, nil
}

func KeyFingerprint(key []byte) string {
	hash := sha256.Sum256(key)
	return strings.ToUpper(hex.EncodeToString(hash[:4]))
}

// BlobDigest binds a staged ciphertext to the reference sent in an encrypted frame.
func BlobDigest(blob []byte) string {
	hash := sha256.Sum256(blob)
	return encoding.EncodeToString(hash[:])
}

func SessionBucket(key []byte, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("agy-e2ee-bucket-v1:" + sessionID))
	return "b_" + encoding.EncodeToString(mac.Sum(nil)[:16])
}

type sealedFrame struct {
	Version int    `json:"v"`
	Nonce   string `json:"n"`
	Cipher  string `json:"ct"`
}

func frameAAD(frame protocol.Envelope) []byte {
	return []byte("agy-e2ee-frame-v1|" + frame.HostID + "|" + string(frame.Type) + "|" + frame.SessionID)
}

func direction(kind protocol.EnvelopeType) string {
	switch kind {
	case protocol.TypeRequest:
		return ClientToHost
	case protocol.TypeResponse, protocol.TypeEvent:
		return HostToClient
	default:
		return ""
	}
}

func validInner(kind protocol.EnvelopeType, inner protocol.EncryptedInner) bool {
	origin := direction(kind)
	return origin != "" && inner.Dir == origin && inner.Method != "" &&
		(kind == protocol.TypeEvent || inner.ReqID != "") &&
		(kind == protocol.TypeResponse || inner.Error == nil)
}

func SealFrame(key []byte, hostID string, kind protocol.EnvelopeType, inner protocol.EncryptedInner) (protocol.Envelope, error) {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return protocol.Envelope{}, err
	}
	return sealFrame(key, hostID, kind, inner, nonce)
}

func sealFrame(key []byte, hostID string, kind protocol.EnvelopeType, inner protocol.EncryptedInner, nonce []byte) (protocol.Envelope, error) {
	if hostID == "" || !validInner(kind, inner) {
		return protocol.Envelope{}, errors.New("invalid encrypted frame metadata")
	}
	gcm, err := aesGCM(key)
	if err != nil {
		return protocol.Envelope{}, err
	}
	body, err := json.Marshal(inner)
	if err != nil {
		return protocol.Envelope{}, err
	}
	if len(body) > protocol.MaxEncryptedPlaintextBytes {
		return protocol.Envelope{}, errors.New("encrypted frame payload is too large")
	}
	frame := protocol.Envelope{Version: protocol.Version, HostID: hostID, Type: kind,
		Method: protocol.MethodEncryptedFrame, SessionID: SessionBucket(key, inner.SessionID)}
	frame.Data = protocol.JSON(sealedFrame{1, encoding.EncodeToString(nonce), encoding.EncodeToString(gcm.Seal(nil, nonce, body, frameAAD(frame)))})
	return frame, nil
}

// OpenFrame authenticates the direction and bucket. A response must also match
// the request ID the client sent inside its encrypted frame.
func OpenFrame(key []byte, frame protocol.Envelope, expectedReqID string) (protocol.EncryptedInner, error) {
	var inner protocol.EncryptedInner
	var sealed sealedFrame
	if frame.Version != protocol.Version || frame.HostID == "" || frame.Method != protocol.MethodEncryptedFrame ||
		frame.Error != nil || json.Unmarshal(frame.Data, &sealed) != nil || sealed.Version != 1 {
		return inner, errors.New("invalid encrypted frame")
	}
	nonce, err := encoding.DecodeString(sealed.Nonce)
	if err != nil || len(nonce) != nonceSize {
		return inner, errors.New("invalid frame nonce")
	}
	ciphertext, err := encoding.DecodeString(sealed.Cipher)
	if err != nil {
		return inner, err
	}
	gcm, err := aesGCM(key)
	if err != nil {
		return inner, err
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, frameAAD(frame))
	if err != nil {
		return inner, err
	}
	if len(plain) > protocol.MaxEncryptedPlaintextBytes || json.Unmarshal(plain, &inner) != nil ||
		!validInner(frame.Type, inner) || frame.SessionID != SessionBucket(key, inner.SessionID) ||
		(frame.Type == protocol.TypeResponse && inner.ReqID != expectedReqID) {
		return protocol.EncryptedInner{}, errors.New("encrypted frame metadata did not match")
	}
	return inner, nil
}

func aesGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("AES-256 requires a 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func blobAAD(hostID, dir string) ([]byte, error) {
	if hostID == "" || (dir != ClientToHost && dir != HostToClient) {
		return nil, errors.New("invalid encrypted attachment metadata")
	}
	return []byte("agy-e2ee-blob-v1|" + hostID + "|" + dir), nil
}

func SealBlob(key []byte, hostID, dir string, plain []byte) ([]byte, error) {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return sealBlob(key, hostID, dir, plain, nonce)
}

func sealBlob(key []byte, hostID, dir string, plain, nonce []byte) ([]byte, error) {
	if len(plain) > protocol.MaxAttachmentBytes {
		return nil, errors.New("encrypted attachment payload is too large")
	}
	aad, err := blobAAD(hostID, dir)
	if err != nil {
		return nil, err
	}
	gcm, err := aesGCM(key)
	if err != nil {
		return nil, err
	}
	result := make([]byte, 0, len(blobHeader)+nonceSize+len(plain)+gcm.Overhead())
	result = append(result, blobHeader...)
	result = append(result, nonce...)
	return gcm.Seal(result, nonce, plain, aad), nil
}

func OpenBlob(key []byte, hostID, dir string, data []byte) ([]byte, error) {
	aad, err := blobAAD(hostID, dir)
	if err != nil {
		return nil, err
	}
	gcm, err := aesGCM(key)
	if err != nil {
		return nil, err
	}
	const bodyStart = len(blobHeader) + nonceSize
	if len(data) < bodyStart+gcm.Overhead() || len(data) > bodyStart+protocol.MaxAttachmentBytes+gcm.Overhead() ||
		string(data[:len(blobHeader)]) != blobHeader {
		return nil, errors.New("invalid encrypted attachment")
	}
	return gcm.Open(data[bodyStart:bodyStart], data[len(blobHeader):bodyStart], data[bodyStart:], aad)
}
