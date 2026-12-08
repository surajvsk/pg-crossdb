package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/surajvsk/pg-crossdb/config"
	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/executor"
	"github.com/surajvsk/pg-crossdb/internal/gateway"
	"github.com/surajvsk/pg-crossdb/internal/optimizer"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/telemetry"
)

const (
	startupTimeout  = 15 * time.Second
	shutdownTimeout = 10 * time.Second
	metadataTTL     = 5 * time.Minute
)

func main() {
	configPath := flag.String("config", "config/databases.yaml", "Path to PG CrossDB YAML configuration file")
	checkOnly := flag.Bool("check", false, "Validate configuration and verify database connections, then exit")
	flag.Parse()

	if err := run(*configPath, *checkOnly); err != nil {
		fmt.Fprintf(os.Stderr, "pg-crossdb error: %v\n", err)
		os.Exit(1)
	}
}

func run(configPath string, checkOnly bool) error {
	_ = config.LoadDotEnv(".env")

	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := telemetry.NewLogger(cfg.Server.LogLevel, os.Stdout)
	logger.Info("PG CrossDB starting...",
		"config", configPath,
		"read_only", cfg.Server.IsReadOnly(),
		"query_timeout", cfg.Server.QueryTimeout.String(),
	)

	startupCtx, cancelStartup := context.WithTimeout(context.Background(), startupTimeout)
	defer cancelStartup()

	connMgr, err := connector.NewManager(startupCtx, cfg, logger, nil)
	if err != nil {
		return fmt.Errorf("connect databases: %w", err)
	}
	defer connMgr.CloseAll()

	statuses := connMgr.HealthCheck(startupCtx)
	for _, st := range statuses {
		if !st.Healthy {
			return fmt.Errorf("health check failed for database %q: %w", st.Alias, st.Err)
		}
		logger.Info("database health check passed",
			"alias", st.Alias,
			"latency_ms", st.Latency.Milliseconds(),
		)
	}

	if checkOnly {
		logger.Info("configuration and database connectivity verified")
		return nil
	}

	cat := catalog.NewCatalog(connMgr, nil, metadataTTL)
	engine := executor.NewEngine(connMgr, cat, logger)
	engine.SetOptimizer(optimizer.Optimize, func(lp planner.LogicalPlan) string {
		return optimizer.EstimateCost(lp).Summary()
	})
	if cfg.Server.MemoryLimitMB > 0 {
		engine.SetMemoryLimit(cfg.Server.MemoryLimitMB * 1024 * 1024)
	}

	var tlsCfg *tls.Config
	if cfg.Server.TLSCertFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("load TLS keypair: %w", err)
		}
		tlsCfg = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		}
		logger.Info("gateway TLS enabled")
	}

	var auth gateway.Authenticator = gateway.TrustAuthenticator{}
	if gwPass := os.Getenv("CROSSDB_GATEWAY_PASSWORD"); gwPass != "" {
		auth = gateway.PasswordAuthenticator{
			Username: os.Getenv("CROSSDB_GATEWAY_USER"),
			Password: gwPass,
		}
		logger.Info("gateway password authentication enabled")
	}

	metrics := telemetry.NewMetrics(connMgr)

	var metricsSrv *http.Server
	if cfg.Server.MetricsAddr != "" {
		metricsSrv = &http.Server{
			Addr:              cfg.Server.MetricsAddr,
			Handler:           metrics.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			logger.Info("metrics and health server listening", "address", cfg.Server.MetricsAddr)
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("metrics server error", "error", err)
			}
		}()
	}

	srv := gateway.NewServer(gateway.Options{
		ServerConfig:  cfg.Server,
		Authenticator: auth,
		Handler:       engine,
		TLSConfig:     tlsCfg,
		Metrics:       metrics,
		Logger:        logger,
	})

	if _, err := srv.Listen(); err != nil {
		return fmt.Errorf("start gateway listener: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ctx)
	}()

	select {
	case err := <-serveErrCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining client sessions")
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancelShutdown()
		if metricsSrv != nil {
			_ = metricsSrv.Shutdown(shutdownCtx)
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Warn("gateway shutdown timed out", "error", err)
		}
		return <-serveErrCh
	}
}
