package e2ee

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const vectorKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
const vectorFrame = "PCC7frGNrX-ve7X41JoLBOy49BqDHjEYGkvH9ngac9tufueYjfsw6AbNCYz84gVLiyoT5DW4gfYd5U9oUYfX1NJOowv-4ARNPjDDHM21LIsK4utOVAcyHJzfpLdahNz1v9pjxMwkpHbxPkPPTCGwBu2QpxOkC9iXJdkHlw"
const vectorBlob = "QUdZRQEAAQIDBAUGBwgJCgsvZ7p3qsWkcuEky4yAe48Pv4J8Dkjb8ENV4Q"

func TestCrossPlatformVectors(t *testing.T) {
	key, err := ParseKey(vectorKey)
	if err != nil || KeyFingerprint(key) != "630DCD29" {
		t.Fatal("key or fingerprint differs from vector")
	}
	if _, err := ParseKey(vectorKey + "="); err == nil {
		t.Fatal("noncanonical key accepted")
	}
	const host, session = "host-vector", "private-session"
	if SessionBucket(key, session) != "b_D5TWah4xl7mtfjzZP3qJKA" || SessionBucket(key, "") != "" {
		t.Fatal("session bucket differs from vector")
	}
	nonce := key[:12]
	inner := protocol.EncryptedInner{Method: "sessions.send", SessionID: session, ReqID: "req-1", Dir: ClientToHost,
		Data: protocol.JSON(map[string]string{"text": "hello"})}
	frame, err := sealFrame(key, host, protocol.TypeRequest, inner, nonce)
	var sealed sealedFrame
	if err != nil || json.Unmarshal(frame.Data, &sealed) != nil || sealed.Cipher != vectorFrame {
		t.Fatalf("frame differs from vector: %v", err)
	}
	frame.ID, frame.Seq = "relay-reassigned", 42
	opened, err := OpenFrame(key, frame, "")
	if err != nil || opened.SessionID != session || opened.ReqID != inner.ReqID || string(opened.Data) != string(inner.Data) {
		t.Fatalf("could not open vector after routing: %v", err)
	}
	for _, field := range []string{"host", "type", "bucket", "ciphertext"} {
		t.Run(field, func(t *testing.T) {
			tampered := frame
			switch field {
			case "host":
				tampered.HostID = "another-host"
			case "type":
				tampered.Type = protocol.TypeEvent
			case "bucket":
				tampered.SessionID = SessionBucket(key, "another-session")
			case "ciphertext":
				changed := sealed
				changed.Cipher = "Q" + sealed.Cipher[1:]
				tampered.Data = protocol.JSON(changed)
			}
			if _, err := OpenFrame(key, tampered, ""); err == nil {
				t.Fatal("tampered frame authenticated")
			}
		})
	}
	inner.Dir = HostToClient
	reply, err := SealFrame(key, host, protocol.TypeResponse, inner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFrame(key, reply, "req-2"); err == nil {
		t.Fatal("reply accepted under another request")
	}
	if _, err := OpenFrame(key, reply, inner.ReqID); err != nil {
		t.Fatal(err)
	}
	if _, err := SealFrame(key, host, protocol.TypeRequest, inner); err == nil {
		t.Fatal("host-to-client direction used for a client request")
	}
	blob, err := sealBlob(key, host, HostToClient, []byte("hello file"), nonce)
	if err != nil || encoding.EncodeToString(blob) != vectorBlob {
		t.Fatalf("attachment differs from vector: %v", err)
	}
	if _, err := OpenBlob(key, host, ClientToHost, slices.Clone(blob)); err == nil {
		t.Fatal("attachment accepted in the wrong direction")
	}
	altered := slices.Clone(blob)
	altered[len(altered)-1] ^= 1
	if _, err := OpenBlob(key, host, HostToClient, altered); err == nil {
		t.Fatal("attachment tampering accepted")
	}
	if plain, err := OpenBlob(key, host, HostToClient, blob); err != nil || string(plain) != "hello file" {
		t.Fatalf("attachment vector could not decrypt: %v", err)
	}
}
