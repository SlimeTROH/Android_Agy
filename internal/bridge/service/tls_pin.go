package service

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

func relayTLSConfig(socketURL, pin string) (*tls.Config, error) {
	if pin == "" {
		return nil, nil
	}
	encoded, ok := strings.CutPrefix(pin, "sha256/")
	digest, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if !ok || err != nil || len(digest) != sha256.Size || base64.StdEncoding.EncodeToString(digest) != encoded {
		return nil, errors.New("relay TLS pin must be sha256/ followed by the standard base64 encoding of a 32-byte SHA-256 digest")
	}
	endpoint, err := url.Parse(socketURL)
	if err != nil || endpoint.Scheme != "wss" || endpoint.Hostname() == "" {
		return nil, errors.New("relay TLS pin requires a wss:// relay in relay mode")
	}
	host := endpoint.Hostname()
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: host,
		// The pinned public key is the trust anchor. Verify the leaf's lifetime
		// and endpoint identity in addition to checking that key.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("pinned relay presented no certificate")
			}
			leaf, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("parse pinned relay certificate: %w", err)
			}
			now := time.Now()
			if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
				return errors.New("pinned relay certificate is outside its validity period")
			}
			if err := leaf.VerifyHostname(host); err != nil {
				return fmt.Errorf("pinned relay certificate hostname verification: %w", err)
			}
			actual := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
			if subtle.ConstantTimeCompare(actual[:], digest) != 1 {
				return errors.New("relay TLS SPKI pin mismatch")
			}
			return nil
		},
	}, nil
}

func relayShouldBypassProxy(rawURL string, pinned bool) bool {
	if pinned {
		return true
	}
	endpoint, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	_, err = netip.ParseAddr(endpoint.Hostname())
	return err == nil
}

func pinnedRelayTransport(config *tls.Config, relayURL string) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// net/http configures ALPN on its own TLS config when it enables HTTP/2.
	transport.TLSClientConfig = config.Clone()
	if relayShouldBypassProxy(relayURL, config != nil) {
		transport.Proxy = nil
	}
	return transport
}

func relayWebSocketTLSConfig(config *tls.Config) *tls.Config {
	cloned := config.Clone()
	if cloned != nil {
		// Gorilla's WebSocket upgrade uses HTTP/1.1.
		cloned.NextProtos = []string{"http/1.1"}
	}
	return cloned
}
