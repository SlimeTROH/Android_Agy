package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/androidagy/androidagy/internal/auth"
	"github.com/androidagy/androidagy/internal/relay"
	"github.com/androidagy/androidagy/pkg/protocol"
)

func main() {
	var options relayOptions
	listen := flag.String("listen", "127.0.0.1:8787", "HTTP or HTTPS listen address")
	flag.StringVar(&options.publicURL, "public-url", os.Getenv("AGY_RELAY_PUBLIC_URL"), "advertised relay origin (http or https)")
	flag.StringVar(&options.enrollment, "enrollment-key", "", "key for first-time host enrollment (defaults to AGY_RELAY_ENROLLMENT_KEY)")
	flag.StringVar(&options.stateDir, "state-dir", filepath.Join(".androidagy", "relay"), "persistent relay state directory")
	flag.BoolVar(&options.selfSigned, "tls-self-signed", false, "enable native TLS with a persistent self-signed certificate")
	flag.StringVar(&options.sans, "tls-san", "", "additional DNS or IP SANs for the self-signed certificate, separated by commas")
	flag.StringVar(&options.certPath, "tls-cert", "", "certificate chain PEM file for native TLS")
	flag.StringVar(&options.keyPath, "tls-key", "", "private key PEM file for native TLS")
	flag.BoolVar(&options.autoEnrollment, "auto-enrollment-key", false, "generate and persist an enrollment key if none is supplied")
	flag.StringVar(&options.configPath, "write-bridge-config", "", "write a private bridge configuration JSON file to this path")
	open, _ := strconv.ParseBool(os.Getenv("AGY_RELAY_OPEN_ENROLLMENT"))
	flag.BoolVar(&options.openEnrollment, "open-enrollment", open, "allow hosts to enroll with their own credentials")
	flag.IntVar(&options.maxHosts, "max-hosts", 10000, "maximum registered hosts")
	flag.Parse()
	if options.enrollment == "" {
		options.enrollment = os.Getenv("AGY_RELAY_ENROLLMENT_KEY")
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, listener, options); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, listener net.Listener, options relayOptions) error {
	settings, err := prepareRelay(options)
	if err != nil {
		return err
	}
	store, err := auth.Open(filepath.Join(options.stateDir, "relay.json"), []byte(os.Getenv("AGY_RELAY_SIGNING_KEY")))
	if err != nil {
		return err
	}
	hub, err := relay.New(relay.Config{Store: store, EnrollmentKey: settings.EnrollmentKey, PublicURL: settings.PublicURL,
		Mode: "relay", OpenEnrollment: options.openEnrollment, MaxHosts: options.maxHosts})
	if err != nil {
		return err
	}
	defer hub.Close()
	if options.configPath != "" {
		if err := settings.writeBridgeConfig(options.configPath); err != nil {
			return err
		}
	}
	server := &http.Server{
		Handler: hub, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute,
		ReadTimeout: 60 * time.Second,
		// Attachments set their own deadlines and upgraded WebSockets use their own timers.
		WriteTimeout: 0,
	}
	if settings.certificate != nil {
		server.TLSConfig = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{*settings.certificate},
		}
		server.Protocols = new(http.Protocols)
		server.Protocols.SetHTTP1(true)
		server.Protocols.SetHTTP2(true)
	}
	done := make(chan error, 1)
	go func() {
		if server.TLSConfig != nil {
			done <- server.ServeTLS(listener, "", "")
			return
		}
		done <- server.Serve(listener)
	}()
	log.Printf("Relay listening on %s publicUrl=%s relayWs=%s", listener.Addr(), settings.PublicURL, settings.RelayWS)
	if settings.TLSPin != "" {
		log.Printf("Relay TLS SPKI tlsPin=%s", settings.TLSPin)
	}
	link := protocol.RelayLink{PublicURL: settings.PublicURL, TLSPin: settings.TLSPin}
	if !options.openEnrollment {
		link.EnrollmentKey = settings.EnrollmentKey
	}
	log.Printf("RelayLink %s", link)
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		hub.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}
