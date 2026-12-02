// Command server runs the PayQueue API, the admission controller and all background
// workers behind a single HTTP listener.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/payqueue/busqueue/internal/api"
	"github.com/payqueue/busqueue/internal/auth"
	"github.com/payqueue/busqueue/internal/booking"
	"github.com/payqueue/busqueue/internal/config"
	"github.com/payqueue/busqueue/internal/metrics"
	"github.com/payqueue/busqueue/internal/payment"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	cfg, err := config.Load()
	if err != nil {
		log.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL, log)
	if err != nil {
		log.Error("postgres unavailable", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		cancel()
		log.Error("redis unavailable", "err", err)
		os.Exit(1)
	}
	cancel()
	defer func() { _ = rdb.Close() }()

	q := queue.New(rdb)
	gw, err := buildGateway(cfg)
	if err != nil {
		log.Error("payment gateway configuration", "err", err)
		os.Exit(1)
	}

	authMgr := auth.NewManager(cfg.JWTSecret, cfg.JWTTTL)
	reg := metrics.New()
	svc := booking.NewService(st, q, gw, cfg, log)
	svc.SetMetrics(reg)
	srv := api.NewServer(cfg, st, q, svc, authMgr, log, reg)

	svc.Start(ctx)

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("api listening", "addr", cfg.HTTPAddr, "env", cfg.Env,
			"gateway", gw.Name(), "dev_mode", cfg.DevMode, "static_dir", cfg.StaticDir)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		log.Error("server failed", "err", err)
		os.Exit(1)
	case <-ctx.Done():
	}

	log.Info("shutdown signal received")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShutdown()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown", "err", err)
	}
	log.Info("stopped")
}

func buildGateway(cfg config.Config) (payment.Gateway, error) {
	switch cfg.PaymentGateway {
	case "razorpay":
		return payment.NewRazorpayGateway(cfg.RazorpayKeyID, cfg.RazorpayKeySecret,
			cfg.RazorpayWebhookSecret, cfg.RazorpayAPIBase), nil
	case "stripe":
		return payment.NewStripeGateway(cfg.StripeSecretKey, cfg.StripePublishableKey,
			cfg.StripeWebhookSecret, cfg.PublicBaseURL, cfg.StripeAPIBase), nil
	case "mock":
		if cfg.IsProduction() {
			return nil, errors.New("the sandbox gateway must not be used in production")
		}
		gw := payment.NewMockGateway(cfg.MockGatewayURL, cfg.MockGatewayKeyID,
			cfg.MockGatewayKeySecret, cfg.MockWebhookSecret)
		gw.PublicURL = cfg.MockGatewayPublicURL
		return gw, nil
	default:
		return nil, errors.New("unsupported payment gateway")
	}
}
