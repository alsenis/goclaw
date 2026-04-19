package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nextlevelbuilder/goclaw/internal/codexcontrol"
)

func main() {
	defaultHome := defaultCodexHome()

	addr := flag.String("listen", envOr("GOCLAW_CODEX_BRIDGE_LISTEN", "127.0.0.1:4647"), "listen address")
	token := flag.String("token", os.Getenv("GOCLAW_CODEX_BRIDGE_TOKEN"), "bearer token for bridge auth")
	codexHome := flag.String("codex-home", envOr("GOCLAW_CODEX_HOME", defaultHome), "Codex home directory")
	binary := flag.String("codex-binary", envOr("GOCLAW_CODEX_BINARY", "codex"), "Codex binary path")
	flag.Parse()

	service, err := codexcontrol.NewService(*codexHome, *binary)
	if err != nil {
		log.Fatalf("start codex bridge: %v", err)
	}
	defer service.Close()

	server := &http.Server{
		Addr:              *addr,
		Handler:           codexcontrol.NewServer(service, *token).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	log.Printf("codex bridge listening on %s", *addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("codex bridge serve: %v", err)
	}
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func defaultCodexHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}
