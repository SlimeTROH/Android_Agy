package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/androidagy/androidagy/internal/bridge/service"
)

func main() {
	cfg := service.Config{EnrollmentKey: os.Getenv("AGY_RELAY_ENROLLMENT_KEY")}
	flag.StringVar(&cfg.Mode, "mode", "direct", "direct or relay")
	flag.StringVar(&cfg.Listen, "listen", "0.0.0.0:8787", "LAN relay listen address in direct mode")
	flag.StringVar(&cfg.PublicURL, "public-url", "", "advertised direct-mode origin, defaults to the LAN address")
	flag.StringVar(&cfg.RelayURL, "relay", os.Getenv("AGY_RELAY_URL"), "relay host WebSocket URL in relay mode")
	flag.StringVar(&cfg.RelayLink, "relay-link", os.Getenv("AGY_RELAY_LINK"), "shared agy-relay://v1 link or relay HTTP(S) origin")
	flag.StringVar(&cfg.RelayTLSPin, "relay-tls-pin", os.Getenv("AGY_RELAY_TLS_PIN"), "relay TLS public key pin in sha256/base64 form")
	flag.Func("enrollment-key", "relay enrollment key for a new host", func(key string) error {
		cfg.EnrollmentKey = key
		return nil
	})
	flag.StringVar(&cfg.StateDir, "state-dir", filepath.Join(".androidagy", "bridge"), "persistent bridge state directory")
	flag.StringVar(&cfg.Name, "name", "", "host name shown to paired devices, defaults to the PC name")
	flag.IntVar(&cfg.PairPort, "pair-port", 8788, "loopback pairing page port (0 for a free port)")
	flag.StringVar(&cfg.ACPCommand, "agy", "agy", "agy executable path or command name")
	flag.StringVar(&cfg.ACPHome, "agy-home", "", "optional isolated home for agy subprocesses")
	flag.StringVar(&cfg.DesktopHome, "desktop-home", "", "Antigravity Desktop profile root (defaults to the current user home)")
	flag.Func("workspace", "workspace directory to advertise, repeatable", func(path string) error {
		cfg.Workspaces = append(cfg.Workspaces, path)
		return nil
	})
	flag.Parse()
	cfg.Output, cfg.ErrorOutput = os.Stdout, os.Stderr
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := service.Run(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}
