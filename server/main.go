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
	"github.com/HappyTobi/evcc-cos/server/httpclient"
	"github.com/HappyTobi/evcc-cos/server/invoices"
	"github.com/HappyTobi/evcc-cos/server/logbuffer"
	"github.com/HappyTobi/evcc-cos/server/middleware"
	"github.com/HappyTobi/evcc-cos/server/powerhistory"
	"github.com/HappyTobi/evcc-cos/server/routes"
	"github.com/HappyTobi/evcc-cos/server/version"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the config.yaml file")
	debug := flag.Bool("debug", false, "enable debug logging")
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	// logs retains the most recent records in memory so the status web page
	// can tail them; it wraps the stderr text handler transparently.
	logs := logbuffer.New(300)
	base := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})
	logger := slog.New(logbuffer.NewHandler(base, logs))
	slog.SetDefault(logger)
	logger.Info("starting evcc-cos",
		"version", version.Version,
		"commit", version.Commit,
		"date", version.Date,
	)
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

	settings := cfg.Cos.Settings
	outboundHTTP := httpclient.New(settings.Retry, time.Duration(settings.Sleep)*time.Second)
	chargers := map[string]charger.Charger{}
	for _, cc := range cfg.Chargers {
		c, err := charger.Build(cc, outboundHTTP)
		if err != nil {
			logger.Error("building charger", "name", cc.Name, "err", err)
			os.Exit(1)
		}
		chargers[c.Name()] = c
	}

	evccClient := evcc.New(cfg.Evcc.BaseURL, outboundHTTP)
	// power retains one hour of charge-power samples for the web chart.
	power := powerhistory.New(time.Hour)
	cfgHolder := config.NewHolder(cfg)
	invoiceService := invoices.New(settings.InvoiceFolder, chargers, logger)

	deps := routes.Deps{
		Cfg:            cfgHolder,
		Evcc:           evccClient,
		Chargers:       chargers,
		Logs:           logs,
		Power:          power,
		Invoices:       invoiceService.Store(),
		InvoiceChecker: invoiceService,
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

	// Sample total charge power from evcc every 15s into the rolling history
	// so the web chart has data even when no browser is open.
	go samplePower(ctx, evccClient, power, logger)
	go invoiceService.Run(ctx)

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

// samplePower polls evcc for the total charge power across all loadpoints and
// records it into the rolling history until ctx is cancelled.
func samplePower(ctx context.Context, c *evcc.Client, hist *powerhistory.History, logger *slog.Logger) {
	const interval = 15 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	sample := func() {
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		st, err := c.State(reqCtx)
		if err != nil {
			logger.Debug("power sampler: evcc state failed", "err", err)
			return
		}
		var total float64
		for _, lp := range st.Loadpoints {
			total += lp.ChargePower
		}
		hist.Add(time.Now(), total)
	}

	sample() // seed immediately so the chart isn't empty on first load
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sample()
		}
	}
}
