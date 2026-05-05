// Command evcc-cos starts the HTTP server.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/HappyTobi/evcc-cos/server/charger"
	_ "github.com/HappyTobi/evcc-cos/server/charger/warp" // register warp
	"github.com/HappyTobi/evcc-cos/server/config"
	"github.com/HappyTobi/evcc-cos/server/evcc"
	"github.com/HappyTobi/evcc-cos/server/middleware"
	"github.com/HappyTobi/evcc-cos/server/routes"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the config.yaml file")
	debug := flag.Bool("debug", false, "enable debug logging")
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	logger.Debug("debug logging enabled", "config", *configPath)

	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Warn("loading config, using defaults", "path", *configPath, "err", err)
		cfg = config.Default()
	}
	if err := config.Validate(cfg); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}

	chargers := map[string]charger.Charger{}
	for _, cc := range cfg.Chargers {
		c, err := charger.Build(cc)
		if err != nil {
			logger.Error("building charger", "name", cc.Name, "err", err)
			os.Exit(1)
		}
		chargers[c.Name()] = c
	}

	deps := routes.Deps{
		Cfg:      config.NewHolder(cfg),
		Evcc:     evcc.New(cfg.Evcc.BaseURL),
		Chargers: chargers,
	}

	mux := http.NewServeMux()
	routes.Register(mux, deps)

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           middleware.RequestLogger(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	// Signal-driven graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Server.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			logger.Error("server", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown", "err", err)
			os.Exit(1)
		}
		logger.Info("shutdown complete")
	}
}
