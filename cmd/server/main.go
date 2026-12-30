package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/maintenance"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/web"
)

var Version = "1.18.0"

func main() {
	envFile := flag.String("env", "", "Path to .env config file (optional)")
	flag.Parse()

	if *envFile != "" {
		if err := config.LoadEnvFile(*envFile); err != nil {
			slog.Error("failed to load env file", "path", *envFile, "err", err)
			os.Exit(1)
		}
	} else if _, err := os.Stat(".env"); err == nil {
		_ = config.LoadEnvFile(".env")
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		slog.Error("config error", "err", err)
		os.Exit(1)
	}

	var logOut io.Writer = os.Stdout
	if cfg.LogFile != "" {
		_ = os.MkdirAll(filepath.Dir(cfg.LogFile), 0o755)
		if f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			defer f.Close()
			logOut = io.MultiWriter(os.Stdout, f)
		}
	}
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("database init failed", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	_ = st.MarkAllDevicesOffline(ctx)

	broker := sse.NewBroker()
	agentHub := hub.New(st, Version, logger)
	coord := agent.NewCoordinator(cfg, st, agentHub, broker)
	coord.EnsureExperienceSkill(ctx)
	coord.EnsureServerControlSkill(ctx)
	go coord.SyncExperienceSkillToOpenViking(ctx)
	coord.PrewarmFreeHand(ctx)
	defer coord.StopFreeHand()

	spaFS, err := web.DistFS()
	if err != nil {
		logger.Warn("embedded web/dist unavailable", "err", err)
		spaFS = nil
	}
	apiSrv := api.New(cfg, st, agentHub, broker, coord, Version, spaFS, logger)

	// Background alert evaluation (delayed offline thresholds, recovery, cooldowns).
	go apiSrv.Alerts().Run(ctx)
	go apiSrv.RunSchedules(ctx)
	// Daily SQLite online backup (VACUUM INTO + signing key archival) & audit retention cleanup.
	go maintenance.RunDailyLoop(ctx, st, cfg, apiSrv.UploadRootDir(), logger.Info)

	// Background maintenance: expire stale approvals & sessions.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now().UnixMilli()
				if n, err := st.ExpirePendingApprovals(ctx, now); err == nil && n > 0 {
					logger.Info("expired stale approvals", "count", n)
				}
				_ = st.CleanupExpiredSessions(ctx, now)
			}
		}
	}()

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		logger.Info("remote-agent server starting",
			"version", Version,
			"listen", cfg.ListenAddr,
			"public_url", cfg.PublicURL,
			"db", st.Dialect(),
			"llm_configured", cfg.LLMConfigured(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	apiSrv.StopWeixin()
	_ = httpSrv.Shutdown(shutdownCtx)
}
