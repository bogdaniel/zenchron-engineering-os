package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/updater"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) == 1 {
		return startManaged()
	}
	switch os.Args[1] {
	case "build-info":
		return json.NewEncoder(os.Stdout).Encode(map[string]int{
			"state_schema_version": updater.StateSchemaVersion, "protocol_version": workerapi.ProtocolVersion,
		})
	case "install":
		return installManaged()
	case "start":
		return startManaged()
	case "managed":
		return runManaged()
	case "serve":
		return runControlPlane()
	case "status":
		return showManagedStatus(&http.Client{Timeout: 5 * time.Second})
	case "doctor":
		return showManagedDoctor()
	case "auth":
		return runAuthCommand(os.Args[2:])
	default:
		return fmt.Errorf("unknown command %q; use install, start, status, doctor, or auth setup", os.Args[1])
	}
}

func runControlPlane() error {
	addr := os.Getenv("ZENCHRON_LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	auth, configured, err := loadAuthConfig()
	if err != nil {
		return err
	}
	if !isLoopbackHost(host) && !configured {
		return fmt.Errorf("non-loopback listen address requires GitHub authentication and worker credentials")
	}
	if !isLoopbackHost(host) && auth.access == nil {
		return fmt.Errorf("non-loopback listen address requires ZENCHRON_ACCESS_FILE; the shared worker token is for loopback use only")
	}
	if !isLoopbackHost(host) && !auth.https {
		return fmt.Errorf("ZENCHRON_PUBLIC_URL must use https for a non-loopback control plane")
	}
	if _, err := loadWebhookSecret(); err != nil {
		return err
	}
	if err := validateGitHubAppRoles(os.Getenv); err != nil {
		return err
	}
	dataDir, err := controlPlaneDataDirectory()
	if err != nil {
		return err
	}
	if auth != nil {
		auth.statusGrants = newSystemStatusGrantStore(dataDir)
	}
	lock, err := acquireControlPlaneLock(dataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if auth != nil {
		auth.sessionRevocations, err = loadSessionRevocations(filepath.Join(dataDir, "auth-sessions.json"))
		if err != nil {
			return err
		}
	}
	handler, err := newPersistentMux(dataDir, auth)
	if err != nil {
		return fmt.Errorf("initialize control-plane state: %w", err)
	}
	background, _ := handler.(controlPlane)
	handler = authHandler(handler, auth)

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	server := newControlPlaneHTTPServer(handler)
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener)
	}()
	log.Printf("Zenchron control plane listening on %s", listener.Addr())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Background reconciliation stops with the server and is joined before run returns.
	backgroundDone := make(chan struct{})
	go func() {
		defer close(backgroundDone)
		if background.objectives != nil {
			background.runBackground(ctx)
		}
	}()
	defer func() {
		stop()
		<-backgroundDone
	}()
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shut down HTTP server: %w", err)
		}
		if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
		return nil
	}
}

func newControlPlaneHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
}
