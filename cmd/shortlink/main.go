// Command shortlink runs the URL shortener HTTP service.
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

	"github.com/neyoshiiuem/go-shortlink/internal/config"
	"github.com/neyoshiiuem/go-shortlink/internal/httpapi"
	"github.com/neyoshiiuem/go-shortlink/internal/ratelimit"
	"github.com/neyoshiiuem/go-shortlink/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	limiter := ratelimit.New(cfg.RateLimitRPS, cfg.RateLimitBurst)
	go evictIdleBuckets(ctx, limiter)

	srv := &http.Server{
		Addr: cfg.Addr,
		Handler: httpapi.New(httpapi.Options{
			Store:      st,
			BaseURL:    cfg.BaseURL,
			Limiter:    limiter,
			Logger:     log,
			TrustProxy: cfg.TrustProxy,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "store", cfg.Store,
			"rate_limit_rps", cfg.RateLimitRPS, "rate_limit_burst", cfg.RateLimitBurst)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		// ListenAndServe only returns before Shutdown on a real failure,
		// such as the port already being in use.
		return fmt.Errorf("listen: %w", err)
	case <-ctx.Done():
	}

	stop() // a second signal now kills the process immediately
	log.Info("shutting down", "timeout", cfg.ShutdownTimeout.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}

func openStore(ctx context.Context, cfg config.Config) (store.Store, error) {
	switch cfg.Store {
	case "redis":
		connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		r, err := store.NewRedis(connectCtx, cfg.RedisURL, "shortlink:")
		if err != nil {
			return nil, fmt.Errorf("redis: %w", err)
		}
		return r, nil
	default:
		return store.NewMemory(time.Minute), nil
	}
}

// evictIdleBuckets bounds limiter memory by dropping buckets that have
// fully refilled, which are equivalent to having no bucket at all.
func evictIdleBuckets(ctx context.Context, l *ratelimit.Limiter) {
	idle := max(l.FullRefill(), time.Minute)
	t := time.NewTicker(idle)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n := l.Cleanup(idle); n > 0 {
				slog.Debug("evicted idle rate-limit buckets", "count", n)
			}
		}
	}
}
