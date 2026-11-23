package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ai-poker/poker/internal/app"
	"ai-poker/poker/internal/httpapi"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	addr := listenAddr()
	pool := httpapi.ParseInt64(env("POKER_TEAM_POOL", "100000000"), 100000000)
	dataDir := env("POKER_DATA_DIR", "./data")
	store, err := app.OpenStore(dataDir, pool)
	if err != nil {
		logger.Error("open store", "error", err)
		os.Exit(1)
	}
	defer store.Close()
	stopBackups := store.StartBackups(
		env("POKER_BACKUP_DIR", filepath.Join(dataDir, "backups")),
		int(httpapi.ParseInt64(env("POKER_BACKUP_KEEP", "7"), 7)),
		duration("POKER_BACKUP_INTERVAL", "24h"),
		logger,
	)
	defer stopBackups()
	adminSecret := env("POKER_ADMIN_SECRET", "local-admin")
	if authMode := env("POKER_AUTH_MODE", "passcode"); authMode != "passcode" {
		logger.Error("POKER_AUTH_MODE must be passcode; switchable demo identities are no longer supported")
		os.Exit(1)
	}
	if adminSecret == "local-admin" && !strings.HasPrefix(addr, "127.0.0.1:") && !strings.HasPrefix(addr, "localhost:") {
		logger.Error("refusing to expose the default development admin password; set POKER_ADMIN_SECRET")
		os.Exit(1)
	}
	handler := httpapi.New(store, httpapi.Config{
		AdminSecret:   adminSecret,
		SessionSecret: env("POKER_SESSION_SECRET", adminSecret+"-session"),
		WebDir:        env("POKER_WEB_DIR", ""),
	}, logger)
	server := &http.Server{
		Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second,
		// No write timeout: /events is a long-lived SSE stream, and a deadline
		// here would sever it on every reconnect cycle. Idle writes are kept
		// alive by the 20s keepalive comment in the stream handler.
		WriteTimeout: 0, IdleTimeout: 75 * time.Second,
	}
	go func() {
		logger.Info("AI Poker is ready", "address", addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("serve", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
}

// listenAddr prefers an explicit POKER_ADDR, then the PORT variable that cloud
// sandboxes inject (binding all interfaces, since the edge proxy connects from
// outside the container), and finally the loopback address used in local runs.
func listenAddr() string {
	if addr := os.Getenv("POKER_ADDR"); addr != "" {
		return addr
	}
	if port := os.Getenv("PORT"); port != "" {
		return "0.0.0.0:" + port
	}
	return "127.0.0.1:8080"
}

// duration reads a Go duration such as "24h" or "30m"; a typo falls back to the
// default instead of silently disabling backups.
func duration(key, fallback string) time.Duration {
	value, err := time.ParseDuration(env(key, fallback))
	if err != nil || value <= 0 {
		parsed, _ := time.ParseDuration(fallback)
		return parsed
	}
	return value
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
