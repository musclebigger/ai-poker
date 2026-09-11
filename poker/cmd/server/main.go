package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ai-poker/poker/internal/app"
	"ai-poker/poker/internal/httpapi"
	"ai-poker/poker/internal/oneapi"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	addr := env("POKER_ADDR", "127.0.0.1:8080")
	pool := httpapi.ParseInt64(env("POKER_TEAM_POOL", "100000000"), 100000000)
	members := strings.Split(env("POKER_TEAM_MEMBERS", "alice,bob,carol,david"), ",")
	for i := range members {
		members[i] = strings.TrimSpace(members[i])
	}
	store, err := app.OpenStore(env("POKER_DATA_DIR", "./data"), pool, members)
	if err != nil {
		logger.Error("open store", "error", err)
		os.Exit(1)
	}
	oneAPI := oneapi.New(os.Getenv("ONE_API_BASE_URL"), os.Getenv("ONE_API_ADMIN_TOKEN"))
	adminSecret := env("POKER_ADMIN_SECRET", "local-admin")
	authMode := env("POKER_AUTH_MODE", "demo")
	if authMode != "demo" && authMode != "passcode" {
		logger.Error("POKER_AUTH_MODE must be demo or passcode")
		os.Exit(1)
	}
	if adminSecret == "local-admin" && !strings.HasPrefix(addr, "127.0.0.1:") && !strings.HasPrefix(addr, "localhost:") {
		logger.Error("refusing to expose the default development admin password; set POKER_ADMIN_SECRET")
		os.Exit(1)
	}
	handler := httpapi.New(store, oneAPI, httpapi.Config{
		AdminSecret:   adminSecret,
		AuthMode:      authMode,
		SessionSecret: env("POKER_SESSION_SECRET", adminSecret+"-session"),
	}, logger)
	server := &http.Server{
		Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 75 * time.Second,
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

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
