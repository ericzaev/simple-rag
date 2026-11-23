// Command server runs migrations, then serves the API, the embedded SPA and the River worker.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/jobs"
	"rag-assistant/server/internal/spa"
	"rag-assistant/server/migrations"
)

type config struct {
	DatabaseURL  string
	QdrantURL    string // used once Knowledge Bases land (vector module)
	ListenAddr   string
	CookieSecure bool
}

func loadConfig() (config, error) {
	var missing []string
	need := func(k string) string {
		v, ok := os.LookupEnv(k)
		if !ok || v == "" {
			missing = append(missing, k)
		}
		return v
	}
	c := config{
		DatabaseURL: need("DATABASE_URL"),
		QdrantURL:   need("QDRANT_URL"),
		ListenAddr:  ":8080",
	}
	if v, ok := os.LookupEnv("LISTEN_ADDR"); ok {
		c.ListenAddr = v
	}
	if v, ok := os.LookupEnv("COOKIE_SECURE"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("COOKIE_SECURE: %w", err)
		}
		c.CookieSecure = b
	}
	if len(missing) > 0 {
		return c, fmt.Errorf("missing required env: %v", missing)
	}
	return c, nil
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer pool.Close()
	if err := migrations.Up(ctx, pool); err != nil {
		return err
	}

	authSvc := auth.New(pool)
	handler, err := httpapi.New(httpapi.Deps{
		Logger:       logger,
		Auth:         authSvc,
		SPA:          spa.FS(),
		CookieSecure: cfg.CookieSecure,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr) // fail on a busy port before any worker starts
	if err != nil {
		return fmt.Errorf("listening: %w", err)
	}

	worker, err := jobs.New(pool, logger, authSvc)
	if err != nil {
		ln.Close()
		return err
	}
	// Not the signal context: cancelling it would hard-stop running jobs. Stop below is the soft stop.
	if err := worker.Start(context.WithoutCancel(ctx)); err != nil {
		ln.Close()
		return fmt.Errorf("starting river: %w", err)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute, // room for large uploads; no WriteTimeout because of SSE
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	logger.Info("listening", "addr", ln.Addr().String())

	// One shutdown path for both a signal and a failed server: stop HTTP, then let jobs finish.
	var serveErr error
	select {
	case serveErr = <-errc:
		serveErr = fmt.Errorf("serving http: %w", serveErr)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), jobs.SoftStopTimeout+5*time.Second)
	defer cancel()
	err = errors.Join(serveErr, srv.Shutdown(shutdownCtx), worker.Stop(shutdownCtx))
	logger.Info("shut down")
	return err
}
