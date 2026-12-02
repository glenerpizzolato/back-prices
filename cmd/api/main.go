package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/glenerpizzolato/back-prices/internal/alerts"
	"github.com/glenerpizzolato/back-prices/internal/clients/deepseek"
	"github.com/glenerpizzolato/back-prices/internal/clients/sefaz"
	"github.com/glenerpizzolato/back-prices/internal/config"
	"github.com/glenerpizzolato/back-prices/internal/db"
	"github.com/glenerpizzolato/back-prices/internal/router"
	"github.com/glenerpizzolato/back-prices/internal/store"
	"github.com/glenerpizzolato/lib-core/notify"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("configuration error", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})).
		With("service", cfg.ServiceName, "env", cfg.Env)
	slog.SetDefault(logger)

	pool, err := db.Connect(context.Background(), cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := db.RunMigrations(context.Background(), pool); err != nil {
		logger.Error("database migration failed", "error", err)
		os.Exit(1)
	}

	sefazClient := sefaz.NewClient(cfg.SefazBaseURL, cfg.SefazTimeout)
	watchItems := store.NewWatchItems(pool)
	notifier := notify.New(cfg.DiscordWebhook, cfg.ServiceName, cfg.Env)
	alertsNotifier := notify.New(cfg.DiscordAlertsWebhook, cfg.ServiceName, cfg.Env)
	offerFilter := deepseek.NewClient(cfg.DeepSeekAPIKey, cfg.DeepSeekBaseURL, cfg.DeepSeekModel, cfg.DeepSeekTimeout)
	checker := alerts.NewChecker(
		watchItems,
		sefaz.NewPriceSource(sefazClient, sefaz.DefaultParams, alerts.NewTokenAlerter(alertsNotifier)),
		offerFilter,
		notifier,
	)

	if !notifier.Enabled() {
		logger.Warn("DISCORD_WEBHOOK is not set: alerts are disabled")
	}
	if !alertsNotifier.Enabled() {
		logger.Warn("DISCORD_WEBHOOK_ALERTS is not set: the SEFAZ 401 alert is disabled")
	}
	if !offerFilter.Enabled() {
		logger.Warn("DEEPSEEK_API_KEY is not set: offers are not filtered by the observations")
	}

	server := &http.Server{
		Addr:              fmt.Sprintf(":%s", cfg.Port),
		Handler:           router.NewRouter(cfg, sefazClient, watchItems, checker),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      cfg.CheckTimeout + 30*time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		logger.Info("API server starting", "address", server.Addr, "sefaz_base_url", cfg.SefazBaseURL)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info("shutting down server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("server forced to shutdown", "error", err)
		os.Exit(1)
	}

	logger.Info("server stopped")
}
