// Package service runs the AndroidAgy bridge for the shared conversation store.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/internal/relay"
	"github.com/androidagy/androidagy/pkg/e2ee"
	"github.com/androidagy/androidagy/pkg/protocol"
)

type Config struct {
	Mode          string
	Listen        string
	PublicURL     string
	RelayURL      string
	RelayLink     string
	RelayTLSPin   string
	EnrollmentKey string
	StateDir      string
	Name          string
	PairPort      int
	ACPCommand    string
	ACPHome       string
	DesktopHome   string
	Workspaces    []string
	Output        io.Writer
	ErrorOutput   io.Writer
}

type identity struct {
	ID      string `json:"id"`
	Secret  string `json:"secret"`
	E2EEKey string `json:"e2eeKey,omitempty"`
}

type daemon struct {
	acp               *acp.Manager
	desktop           *desktop.Client
	desktopHome       string
	host              protocol.HostInfo
	workspaces        []protocol.WorkspaceInfo
	pending           *eventQueue
	attachments       *attachmentDownloader
	errors            io.Writer
	desktopCatalog    sync.Map
	desktopModels     sync.Map
	captureScreenshot func(protocol.HostScreenshotRequest) (protocol.HostScreenshotResponse, error)
	turns             turnOwnership
}

func Run(ctx context.Context, cfg Config) error {
	if cfg.RelayLink != "" {
		link, err := protocol.ParseRelayLink(cfg.RelayLink)
		if err != nil {
			return err
		}
		cfg.Mode = "relay"
		cfg.RelayURL = "ws" + strings.TrimPrefix(link.PublicURL, "http") + "/ws/host"
		if link.TLSPin != "" {
			cfg.RelayTLSPin = link.TLSPin
		}
		if link.EnrollmentKey != "" {
			cfg.EnrollmentKey = link.EnrollmentKey
		}
	}
	if cfg.Mode != "direct" && cfg.Mode != "relay" {
		return fmt.Errorf("unknown bridge mode %q", cfg.Mode)
	}
	if cfg.Mode == "relay" && cfg.PublicURL != "" {
		return errors.New("--public-url applies to direct mode; use --relay in relay mode")
	}
	var publicURL, restURL, socketURL string
	if cfg.Mode == "relay" {
		var err error
		restURL, socketURL, err = relayURLs(cfg.RelayURL)
		if err != nil {
			return err
		}
		publicURL = restURL
	}
	tlsConfig, err := relayTLSConfig(socketURL, cfg.RelayTLSPin)
	if err != nil {
		return err
	}
	if cfg.Output == nil {
		cfg.Output = io.Discard
	}
	if cfg.ErrorOutput == nil {
		cfg.ErrorOutput = io.Discard
	}
	if err := os.MkdirAll(cfg.StateDir, 0700); err != nil {
		return err
	}
	workspaces, err := workspaceList(cfg.Workspaces)
	if err != nil {
		return err
	}
	id, err := loadIdentity(filepath.Join(cfg.StateDir, "host.json"))
	if err != nil {
		return err
	}
	key, err := e2ee.ParseKey(id.E2EEKey)
	if err != nil {
		return err
	}
	if cfg.Name == "" {
		cfg.Name, _ = os.Hostname()
		if cfg.Name == "" {
			cfg.Name = "AndroidAgy Bridge"
		}
	}
	var direct *relay.Server
	var listener net.Listener
	if cfg.Mode == "direct" {
		listener, err = net.Listen("tcp", cfg.Listen)
		if err != nil {
			return fmt.Errorf("listen for LAN clients: %w", err)
		}
		defer listener.Close()
		var localURL string
		publicURL, localURL = directURLs(listener.Addr().(*net.TCPAddr))
		if cfg.PublicURL != "" {
			publicURL = cfg.PublicURL
		}
		store, err := auth.Open(filepath.Join(cfg.StateDir, "relay.json"), nil)
		if err != nil {
			return fmt.Errorf("open embedded relay store: %w", err)
		}
		cfg.EnrollmentKey, err = auth.NewSecret()
		if err != nil {
			return err
		}
		direct, err = relay.New(relay.Config{Store: store, EnrollmentKey: cfg.EnrollmentKey, PublicURL: publicURL, Mode: "direct"})
		if err != nil {
			return err
		}
		defer direct.Close()
		restURL = localURL
		socketURL = "ws" + strings.TrimPrefix(localURL, "http") + "/ws/host"
		fmt.Fprintf(cfg.Output, "LAN relay %s\n", publicURL)
	}
	relayTransport := pinnedRelayTransport(tlsConfig, restURL)
	defer relayTransport.CloseIdleConnections()
	pairListener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.PairPort))
	if err != nil {
		return fmt.Errorf("listen for pairing page: %w", err)
	}
	defer pairListener.Close()

	d := &daemon{
		desktop: desktop.New(cfg.DesktopHome), desktopHome: cfg.DesktopHome, workspaces: workspaces,
		host:        protocol.HostInfo{ID: id.ID, Name: cfg.Name, Online: true, Mode: cfg.Mode},
		pending:     newEventQueue(cfg.ErrorOutput),
		attachments: newAttachmentDownloader(restURL, id, cfg.StateDir),
		errors:      cfg.ErrorOutput,
	}
	d.attachments.desktopHome = cfg.DesktopHome
	d.attachments.key = key
	d.attachments.client.Transport = relayTransport
	d.acp, err = acp.New(acp.Config{
		Command: cfg.ACPCommand, HomeDir: cfg.ACPHome, AppDataDir: "antigravity", Stderr: cfg.ErrorOutput,
		StatePath: filepath.Join(cfg.StateDir, "acp.json"), Emit: d.emit,
	})
	if err != nil {
		return err
	}
	remote := &remoteHost{
		id: id, name: cfg.Name, enrollmentKey: cfg.EnrollmentKey,
		key:       key,
		socketURL: socketURL, restURL: restURL, pending: d.pending,
		tlsConfig: tlsConfig,
		execute:   d.execute, output: cfg.Output, errors: cfg.ErrorOutput,
	}
	pairer := newPairing(remote, cfg.Mode, publicURL, cfg.RelayTLSPin, relayTransport)
	ctx, cancel := context.WithCancel(ctx)
	var background sync.WaitGroup
	defer func() {
		cancel()
		_ = d.acp.Close()
		background.Wait()
		remote.commands.Wait()
	}()
	serveErrors := make(chan error, 2)
	if direct != nil {
		go serveHTTP(listener, direct, serveErrors)
	}
	go serveHTTP(pairListener, pairer, serveErrors)
	for _, run := range []func(){func() { d.desktop.Monitor(ctx, d.emitDesktop, d.publishDesktopSummary, d.suppressDesktop) }, func() { remote.run(ctx) }, func() { pairer.run(ctx) }} {
		background.Add(1)
		go func() {
			defer background.Done()
			run()
		}()
	}
	fmt.Fprintf(cfg.Output, "Pairing page http://%s/pair\n", pairListener.Addr())
	select {
	case <-ctx.Done():
		return nil
	case err := <-serveErrors:
		return err
	}
}

func serveHTTP(listener net.Listener, handler http.Handler, failures chan<- error) {
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second,
	}
	if err := server.Serve(listener); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
		failures <- err
	}
}

func loadIdentity(path string) (identity, error) {
	var id identity
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &id); err != nil {
			return id, fmt.Errorf("decode host identity: %w", err)
		}
		if id.ID == "" || len(id.Secret) < 32 {
			return id, errors.New("host identity is missing its ID or credential")
		}
		if id.E2EEKey != "" {
			_, err := e2ee.ParseKey(id.E2EEKey)
			return id, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return id, err
	} else {
		randomID, err := auth.NewSecret()
		if err != nil {
			return id, err
		}
		id.ID = "host-" + randomID[:22]
		id.Secret, err = auth.NewSecret()
		if err != nil {
			return id, err
		}
	}
	id.E2EEKey, err = e2ee.NewKey()
	if err != nil {
		return id, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".host-*.json")
	if err != nil {
		return id, err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(id)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return id, err
	}
	return id, os.Rename(file.Name(), path)
}

func workspaceList(paths []string) ([]protocol.WorkspaceInfo, error) {
	if len(paths) == 0 {
		paths = []string{"."}
	}
	workspaces := make([]protocol.WorkspaceInfo, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(absolute)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("workspace %q is not a directory", absolute)
		}
		if _, duplicate := seen[absolute]; !duplicate {
			seen[absolute] = struct{}{}
			workspaces = append(workspaces, protocol.WorkspaceInfo{Path: absolute, Name: filepath.Base(absolute)})
		}
	}
	return workspaces, nil
}

func relayURLs(value string) (rest, socket string, err error) {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "/ws/host" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("--relay must be a ws:// or wss:// URL ending in /ws/host")
	}
	socket = u.String()
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	default:
		return "", "", errors.New("--relay must use ws:// or wss://")
	}
	u.Path = ""
	return u.String(), socket, nil
}

func directURLs(address *net.TCPAddr) (public, local string) {
	localAddress := *address
	publicAddress := *address
	if address.IP.IsUnspecified() {
		localAddress.IP = net.IPv4(127, 0, 0, 1)
		publicAddress.IP = lanIP()
	}
	return "http://" + publicAddress.String(), "http://" + localAddress.String()
}

func lanIP() net.IP {
	conn, err := net.DialTimeout("udp4", "1.1.1.1:53", time.Second)
	if err == nil {
		ip := conn.LocalAddr().(*net.UDPAddr).IP
		conn.Close()
		if !ip.IsUnspecified() && !ip.IsLoopback() {
			return ip
		}
	}
	addresses, _ := net.InterfaceAddrs()
	for _, address := range addresses {
		if ipnet, ok := address.(*net.IPNet); ok && ipnet.IP.To4() != nil && ipnet.IP.IsPrivate() {
			return ipnet.IP
		}
	}
	return net.IPv4(127, 0, 0, 1)
}
