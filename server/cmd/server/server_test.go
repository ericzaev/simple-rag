package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/jobs"
	"rag-assistant/server/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

func TestRouting_SPAOutsideAPIPrefixesAndJSONInsideThem(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	c := app.Client()

	for _, path := range []string{"/", "/login", "/apps/42/logs"} {
		res, body := app.Call(t, c, "GET", path, nil)
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: want the SPA index, got %d %s", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
		if res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: the index must never be cached, got Cache-Control %q", path, res.Header.Get("Cache-Control"))
		}
		if !strings.Contains(string(body), "<html") {
			t.Errorf("%s: body is not the index: %s", path, body)
		}
	}

	if res, _ := app.Call(t, c, "GET", "/_nuxt/gone-1234.js", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("missing hashed asset: want 404, got %d", res.StatusCode)
	}

	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{
		{"GET", "/api/nope", http.StatusNotFound, "not_found"},
		{"GET", "/v1/nope", http.StatusNotFound, "not_found"},
		{"GET", "/api/auth/login", http.StatusMethodNotAllowed, "method_not_allowed"},
	} {
		res, body := app.Call(t, c, tc.method, tc.path, nil)
		if res.StatusCode != tc.status || testkit.Decode[httpapi.Error](t, body).Error.Code != tc.code {
			t.Errorf("%s %s: want %d %s, got %d %s", tc.method, tc.path, tc.status, tc.code, res.StatusCode, body)
		}
	}
}

func TestShutdown_SIGTERMLetsARunningJobFinish(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string) {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (email, password_hash, role) VALUES ('a@example.com', 'x', 'admin')`)
	exec(`INSERT INTO sessions (token_hash, user_id, expires_at) SELECT 'old'::bytea, id, now() - interval '1 hour' FROM users`)

	// Hold a lock so the purge job blocks mid-run, then enqueue it.
	lockTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lockTx.Rollback(ctx)
	if _, err := lockTx.Exec(ctx, `LOCK TABLE sessions IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	inserter, err := jobs.New(pool, slog.New(slog.DiscardHandler), auth.New(pool), nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	res, err := inserter.Insert(ctx, jobs.PurgeSessionsArgs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	jobState := func() (state string) {
		if err := pool.QueryRow(ctx, `SELECT state FROM river_job WHERE id = $1`, res.Job.ID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	for deadline := time.Now().Add(10 * time.Second); jobState() != "running"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("job never started, state %s", jobState())
		}
	}

	stopped := make(chan error, 1)
	go func() { stopped <- app.Stop() }()
	time.Sleep(500 * time.Millisecond) // SIGTERM has landed while the job is blocked
	if err := lockTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatalf("want a clean exit, got %v", err)
	}
	if s := jobState(); s != "completed" {
		t.Errorf("the job running at SIGTERM must finish, got state %s", s)
	}
}

func TestConfig_PDFTimeoutMustStayBelowTheIndexJobTimeout(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("QDRANT_URL", "http://x")
	t.Setenv("MASTER_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	for v, ok := range map[string]bool{"2m": true, "9m59s": true, "10m": false, "1h": false, "0s": false, "soon": false} {
		t.Setenv("PDFTOTEXT_TIMEOUT", v)
		if _, err := loadConfig(); (err == nil) != ok {
			t.Errorf("PDFTOTEXT_TIMEOUT=%s: want accepted %v, got %v", v, ok, err)
		}
	}
}

func TestConfig_PDFMemoryLimitIsAtLeast64MiB(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("QDRANT_URL", "http://x")
	t.Setenv("MASTER_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	for v, ok := range map[string]bool{"67108864": true, "1073741824": true, "67108863": false, "1000": false, "0": false} {
		t.Setenv("PDFTOTEXT_MAX_MEMORY_BYTES", v)
		if _, err := loadConfig(); (err == nil) != ok {
			t.Errorf("PDFTOTEXT_MAX_MEMORY_BYTES=%s: want accepted %v, got %v", v, ok, err)
		}
	}
}

func TestConfig_TranscribeTimeoutStaysWellUnderRiversStuckJobRescue(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("QDRANT_URL", "http://x")
	t.Setenv("MASTER_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	for v, ok := range map[string]bool{"30m": true, "50m": true, "1s": true, "50m1s": false, "59m": false, "1h": false, "0s": false, "soon": false} {
		t.Setenv("TRANSCRIBE_TIMEOUT", v)
		if _, err := loadConfig(); (err == nil) != ok {
			t.Errorf("TRANSCRIBE_TIMEOUT=%s: want accepted %v, got %v", v, ok, err)
		}
	}
}

func TestConfig_TimezoneIsAnIANANameAndDefaultsToUTC(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("QDRANT_URL", "http://x")
	t.Setenv("MASTER_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if c, err := loadConfig(); err != nil || c.Timezone != time.UTC {
		t.Errorf("no TIMEZONE: want UTC, got %v %v", c.Timezone, err)
	}
	for v, ok := range map[string]bool{"Europe/Moscow": true, "UTC": true, "Mars/Olympus": false, "+03:00": false} {
		t.Setenv("TIMEZONE", v)
		c, err := loadConfig()
		if (err == nil) != ok || ok && c.Timezone.String() != v {
			t.Errorf("TIMEZONE=%s: want accepted %v, got %v %v", v, ok, c.Timezone, err)
		}
	}
}
