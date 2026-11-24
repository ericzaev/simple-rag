// Command server runs migrations, then serves the API, the embedded SPA and the River worker.
//
// `server rotate-master-key` instead re-encrypts every provider API key from
// OLD_MASTER_KEY to NEW_MASTER_KEY (both base64, 32 bytes) in the database at DATABASE_URL.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/apikey"
	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/chat"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/jobs"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
	"rag-assistant/server/internal/spa"
	"rag-assistant/server/internal/vector"
	"rag-assistant/server/migrations"
)

type config struct {
	DatabaseURL       string
	QdrantURL         string
	ListenAddr        string
	CookieSecure      bool
	MasterKey         []byte
	FilesPath         string // the files volume: uploaded originals
	MaxUploadBytes    int64
	MaxUnzippedBytes  int64          // what a docx may unpack to during extraction
	MaxTextBytes      int64          // the most text one uploaded file may yield
	PDFTimeout        time.Duration  // how long pdftotext and pdfimages together may run on one PDF
	PDFMemoryBytes    int64          // the address space pdftotext and pdfimages may use (Linux)
	TranscribeTimeout time.Duration  // how long one audio Document's transcription may run
	Timezone          *time.Location // where "today" is for Classification
}

// rotateConfig is what `rotate-master-key` reads from env.
type rotateConfig struct {
	DatabaseURL    string
	OldKey, NewKey []byte
}

// env reads required variables and names every missing one in a single error.
type env struct{ missing []string }

func (e *env) need(k string) string {
	v, ok := os.LookupEnv(k)
	if !ok || v == "" {
		e.missing = append(e.missing, k)
	}
	return v
}

func (e *env) err() error {
	if len(e.missing) > 0 {
		return fmt.Errorf("missing required env: %v", e.missing)
	}
	return nil
}

func loadRotateConfig() (rotateConfig, error) {
	var e env
	c := rotateConfig{DatabaseURL: e.need("DATABASE_URL")}
	oldKey, newKey := e.need("OLD_MASTER_KEY"), e.need("NEW_MASTER_KEY")
	if err := e.err(); err != nil {
		return c, err
	}
	var err error
	if c.OldKey, err = masterKey("OLD_MASTER_KEY", oldKey); err != nil {
		return c, err
	}
	c.NewKey, err = masterKey("NEW_MASTER_KEY", newKey)
	return c, err
}

// masterKey decodes a base64 master key and checks it is 32 bytes.
func masterKey(name, v string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("%s is not base64: %w", name, err)
	}
	if len(k) != 32 {
		return nil, fmt.Errorf("%s must be 32 bytes, got %d (generate one with `openssl rand -base64 32`)", name, len(k))
	}
	return k, nil
}

func loadConfig() (config, error) {
	var e env
	c := config{
		DatabaseURL: e.need("DATABASE_URL"),
		QdrantURL:   e.need("QDRANT_URL"),
		ListenAddr:  ":8080",
		FilesPath:   "data/files",

		MaxUploadBytes:    50 << 20,
		MaxUnzippedBytes:  256 << 20,
		MaxTextBytes:      64 << 20,
		PDFTimeout:        2 * time.Minute,
		PDFMemoryBytes:    1 << 30,
		TranscribeTimeout: 30 * time.Minute,
		Timezone:          time.UTC,
	}
	mk := e.need("MASTER_KEY")
	if v, ok := os.LookupEnv("LISTEN_ADDR"); ok {
		c.ListenAddr = v
	}
	if v, ok := os.LookupEnv("FILES_PATH"); ok {
		c.FilesPath = v
	}
	for k, dst := range map[string]*int64{
		"MAX_UPLOAD_BYTES": &c.MaxUploadBytes, "MAX_UNZIPPED_BYTES": &c.MaxUnzippedBytes,
		"MAX_EXTRACTED_TEXT_BYTES": &c.MaxTextBytes, "PDFTOTEXT_MAX_MEMORY_BYTES": &c.PDFMemoryBytes,
	} {
		if v, ok := os.LookupEnv(k); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n <= 0 {
				return c, fmt.Errorf("%s must be a positive number of bytes, got %q", k, v)
			}
			*dst = n
		}
	}
	if c.PDFMemoryBytes < 64<<20 {
		return c, fmt.Errorf("PDFTOTEXT_MAX_MEMORY_BYTES must be at least 64 MiB (67108864), or pdftotext cannot start, got %d", c.PDFMemoryBytes)
	}
	if v, ok := os.LookupEnv("PDFTOTEXT_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d >= jobs.IndexDocumentTimeout {
			return c, fmt.Errorf("PDFTOTEXT_TIMEOUT must be a positive duration below the index job's %v, such as 2m, got %q", jobs.IndexDocumentTimeout, v)
		}
		c.PDFTimeout = d
	}
	if v, ok := os.LookupEnv("TRANSCRIBE_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > jobs.MaxTranscribeTimeout {
			return c, fmt.Errorf("TRANSCRIBE_TIMEOUT must be a positive duration up to %v, well before River reruns a job it thinks is stuck, such as 30m, got %q", jobs.MaxTranscribeTimeout, v)
		}
		c.TranscribeTimeout = d
	}
	if v, ok := os.LookupEnv("TIMEZONE"); ok && v != "" {
		loc, err := time.LoadLocation(v) // knowledge embeds time/tzdata, so any IANA name loads
		if err != nil {
			return c, fmt.Errorf("TIMEZONE must be an IANA time zone such as Europe/Moscow, got %q", v)
		}
		c.Timezone = loc
	}
	if v, ok := os.LookupEnv("COOKIE_SECURE"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("COOKIE_SECURE: %w", err)
		}
		c.CookieSecure = b
	}
	if err := e.err(); err != nil {
		return c, err
	}
	var err error
	c.MasterKey, err = masterKey("MASTER_KEY", mk)
	return c, err
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	if len(os.Args) > 1 && os.Args[1] == "rotate-master-key" {
		if err := rotateMasterKey(logger); err != nil {
			logger.Error("rotating the master key failed; nothing was changed", "err", err)
			os.Exit(1)
		}
		return
	}
	if err := run(logger); err != nil {
		logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func rotateMasterKey(logger *slog.Logger) error {
	cfg, err := loadRotateConfig()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer pool.Close()
	n, err := provider.RotateMasterKey(ctx, pool, cfg.OldKey, cfg.NewKey)
	if err != nil {
		return err
	}
	logger.Info("re-encrypted provider API keys; start the server with the new MASTER_KEY", "count", n)
	return nil
}

func run(logger *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		logger.Warn("pdftotext (poppler-utils) is not on PATH, so uploaded PDFs will fail to index")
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
	providers, err := provider.New(pool, cfg.MasterKey)
	if err != nil {
		return err
	}
	kn, err := knowledge.New(pool, providers, vector.New(cfg.QdrantURL), cfg.FilesPath, extract.Limits{
		MaxUnzipped: cfg.MaxUnzippedBytes, MaxText: cfg.MaxTextBytes, PDFTimeout: cfg.PDFTimeout, PDFMemory: cfg.PDFMemoryBytes,
		MaxPDFImages: 1000, MaxPDFImageBytes: 256 << 20,
	}, logger)
	if err != nil {
		return err
	}
	appSvc := apps.New(pool, providers, kn)
	chatSvc, err := chat.New(pool, appSvc, kn, providers, cfg.FilesPath, logger, cfg.Timezone, cfg.MasterKey)
	if err != nil {
		return err
	}
	handler, err := httpapi.New(httpapi.Deps{
		Logger:       logger,
		Auth:         authSvc,
		APIKeys:      apikey.New(pool),
		Providers:    providers,
		Knowledge:    kn,
		Apps:         appSvc,
		Chat:         chatSvc,
		SPA:          spa.FS(),
		CookieSecure: cfg.CookieSecure,

		MaxUploadBytes: cfg.MaxUploadBytes,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr) // fail on a busy port before any worker starts
	if err != nil {
		return fmt.Errorf("listening: %w", err)
	}

	worker, err := jobs.New(pool, logger, authSvc, kn, cfg.TranscribeTimeout)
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
