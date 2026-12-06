package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
)

type relayOptions struct {
	publicURL      string
	enrollment     string
	stateDir       string
	selfSigned     bool
	sans           string
	certPath       string
	keyPath        string
	autoEnrollment bool
	configPath     string
	openEnrollment bool
	maxHosts       int
}

type relaySettings struct {
	PublicURL     string `json:"publicUrl"`
	RelayWS       string `json:"relayWs"`
	EnrollmentKey string `json:"enrollmentKey"`
	TLSPin        string `json:"tlsPin"`
	certificate   *tls.Certificate
}

func prepareRelay(options relayOptions) (relaySettings, error) {
	var settings relaySettings
	hasPEM := options.certPath != "" || options.keyPath != ""
	if options.selfSigned && hasPEM {
		return settings, errors.New("--tls-self-signed cannot be used with --tls-cert or --tls-key")
	}
	if hasPEM && (options.certPath == "" || options.keyPath == "") {
		return settings, errors.New("--tls-cert and --tls-key must be used together")
	}
	if options.sans != "" && !options.selfSigned {
		return settings, errors.New("--tls-san requires --tls-self-signed")
	}
	nativeTLS := options.selfSigned || hasPEM
	if options.publicURL == "" {
		options.publicURL = "http://127.0.0.1:8787"
		if nativeTLS {
			options.publicURL = "https://127.0.0.1:8787"
		}
	}
	base, err := url.Parse(options.publicURL)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		base.Path != "" && base.Path != "/" || base.Scheme != "http" && base.Scheme != "https" {
		return settings, errors.New("relay public URL must be an HTTP(S) origin")
	}
	if nativeTLS && base.Scheme != "https" {
		return settings, errors.New("native TLS requires an HTTPS --public-url")
	}
	host := base.Hostname()
	base.Path, base.RawPath = "", ""
	settings.PublicURL = base.String()
	if base.Scheme == "https" {
		base.Scheme = "wss"
	} else {
		base.Scheme = "ws"
	}
	base.Path = "/ws/host"
	settings.RelayWS = base.String()
	settings.EnrollmentKey, err = relayEnrollmentKey(options)
	if err != nil {
		return settings, err
	}
	tlsDir := filepath.Join(options.stateDir, "tls")
	now := time.Now()
	var cert tls.Certificate
	switch {
	case options.selfSigned:
		names, err := certificateNames(host, options.sans)
		if err != nil {
			return settings, err
		}
		cert, err = selfSignedCertificate(tlsDir, names, now)
		if err != nil {
			return settings, err
		}
	case hasPEM:
		cert, err = loadCertificate(options.certPath, options.keyPath)
		if err != nil {
			return settings, fmt.Errorf("load relay TLS certificate: %w", err)
		}
		if now.Before(cert.Leaf.NotBefore) || now.After(cert.Leaf.NotAfter) {
			return settings, errors.New("relay TLS certificate is outside its validity period")
		}
		if err := cert.Leaf.VerifyHostname(host); err != nil {
			return settings, fmt.Errorf("relay TLS certificate does not cover the public URL host: %w", err)
		}
	default:
		return settings, nil
	}
	digest := sha256.Sum256(cert.Leaf.RawSubjectPublicKeyInfo)
	settings.TLSPin = "sha256/" + base64.StdEncoding.EncodeToString(digest[:])
	if err := writePrivateFile(filepath.Join(tlsDir, "pin.txt"), []byte(settings.TLSPin+"\n")); err != nil {
		return settings, fmt.Errorf("persist relay TLS pin: %w", err)
	}
	settings.certificate = &cert
	return settings, nil
}

func relayEnrollmentKey(options relayOptions) (string, error) {
	key := options.enrollment
	if key == "" && options.openEnrollment {
		return "", nil
	}
	if key == "" && options.autoEnrollment {
		path := filepath.Join(options.stateDir, "enrollment.key")
		saved, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			key, err = auth.NewSecret()
			if err != nil {
				return "", fmt.Errorf("generate enrollment key: %w", err)
			}
			if err := writePrivateFile(path, []byte(key+"\n")); err != nil {
				return "", fmt.Errorf("persist enrollment key: %w", err)
			}
		} else if err != nil {
			return "", fmt.Errorf("read enrollment key: %w", err)
		} else {
			key = strings.TrimRight(string(saved), "\r\n")
		}
	}
	if len(key) < 32 || strings.ContainsAny(key, "\r\n") {
		return "", errors.New("enrollment key must be at least 32 bytes on one line; set AGY_RELAY_ENROLLMENT_KEY or use --auto-enrollment-key")
	}
	return key, nil
}

func certificateNames(host, extras string) ([]string, error) {
	names := []string{host}
	if extras != "" {
		names = append(names, strings.Split(extras, ",")...)
	}
	seen := make(map[string]bool, len(names))
	normalized := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
		if ip := net.ParseIP(name); ip != nil {
			name = ip.String()
		} else if !validDNSName(name) {
			return nil, errors.New("relay TLS SANs must be IP addresses or DNS host names")
		}
		if !seen[name] {
			seen[name] = true
			normalized = append(normalized, name)
		}
	}
	return normalized, nil
}

func validDNSName(name string) bool {
	if len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}

func selfSignedCertificate(dir string, names []string, now time.Time) (tls.Certificate, error) {
	certPath := filepath.Join(dir, "relay.crt")
	keyPath := filepath.Join(dir, "relay.key")
	certPEM, certErr := os.ReadFile(certPath)
	keyPEM, keyErr := os.ReadFile(keyPath)
	if certErr != nil && !errors.Is(certErr, os.ErrNotExist) {
		return tls.Certificate{}, fmt.Errorf("read self-signed relay certificate: %w", certErr)
	}
	if keyErr != nil && !errors.Is(keyErr, os.ErrNotExist) {
		return tls.Certificate{}, fmt.Errorf("read self-signed relay key: %w", keyErr)
	}
	var key *ecdsa.PrivateKey
	switch {
	case certErr == nil:
		if keyErr != nil {
			return tls.Certificate{}, errors.New("self-signed relay certificate exists without its key")
		}
		cert, err := parseKeyPair(certPEM, keyPEM)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("load self-signed relay key pair: %w", err)
		}
		key, _ = cert.PrivateKey.(*ecdsa.PrivateKey)
		if key == nil || key.Curve != elliptic.P256() {
			return tls.Certificate{}, errors.New("self-signed relay key must use ECDSA P-256")
		}
		if !now.Before(cert.Leaf.NotBefore) && now.Before(cert.Leaf.NotAfter) && coversNames(cert.Leaf, names) {
			return cert, nil
		}
	case keyErr == nil:
		// Recover an initial key written before an interrupted certificate write.
		block, _ := pem.Decode(keyPEM)
		if block != nil && block.Type == "EC PRIVATE KEY" {
			key, _ = x509.ParseECPrivateKey(block.Bytes)
		}
		if key == nil || key.Curve != elliptic.P256() {
			return tls.Certificate{}, errors.New("invalid persisted ECDSA P-256 relay key")
		}
	default:
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("generate relay TLS key: %w", err)
		}
		der, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("encode relay TLS key: %w", err)
		}
		keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
		if err := writePrivateFile(keyPath, keyPEM); err != nil {
			return tls.Certificate{}, fmt.Errorf("persist relay TLS key: %w", err)
		}
	}
	// Reissue with the persisted key when SANs change or the certificate expires.
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate relay TLS certificate serial: %w", err)
	}
	template := &x509.Certificate{
		SerialNumber: serial.SetBit(serial, 128, 1),
		Subject:      pkix.Name{CommonName: names[0]},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, name)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate relay TLS certificate: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	cert, err := parseKeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := writePrivateFile(certPath, certPEM); err != nil {
		return tls.Certificate{}, fmt.Errorf("persist relay TLS certificate: %w", err)
	}
	return cert, nil
}

func coversNames(cert *x509.Certificate, names []string) bool {
	for _, name := range names {
		if cert.VerifyHostname(name) != nil {
			return false
		}
	}
	return true
}

func loadCertificate(certPath, keyPath string) (tls.Certificate, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return tls.Certificate{}, err
	}
	return parseKeyPair(certPEM, keyPEM)
}

func parseKeyPair(certPEM, keyPEM []byte) (tls.Certificate, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err == nil && cert.Leaf == nil {
		cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
	}
	return cert, err
}

func (settings relaySettings) writeBridgeConfig(path string) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := writePrivateFile(path, append(data, '\n')); err != nil {
		return fmt.Errorf("write bridge configuration: %w", err)
	}
	return nil
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".relay-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := protectPrivateFile(file.Name()); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
