// Package testkit boots the real server binary against Postgres and Qdrant in
// testcontainers, plus a fake OpenAI-compatible server. Every package that tests
// through the HTTP seam calls Main from its TestMain and NewApp in each test.
package testkit

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/modules/qdrant"

	"rag-assistant/server/migrations"
)

// MasterKey is the MASTER_KEY every App gets unless Restart overrides it.
const MasterKey = "dGVzdGtpdC1tYXN0ZXIta2V5LTMyLWJ5dGVzLWxvbmc="

const (
	postgresImage = "postgres:18"
	qdrantImage   = "qdrant/qdrant:v1.16.3"
	templateDB    = "rag_template"
)

// shared is used by the tests of one package; Main sets it before any test runs.
var shared struct {
	adminDSN  *url.URL // points at the "postgres" database
	qdrantURL string
	tmpDir    string

	createMu sync.Mutex // CREATE DATABASE … TEMPLATE refuses concurrent use of the template
	dbSeq    atomic.Int64

	buildOnce sync.Once
	binPath   string
	buildErr  error
}

// Main starts the containers, migrates a template database and runs the tests.
func Main(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()
	var (
		pg     *postgres.PostgresContainer
		qd     *qdrant.QdrantContainer
		pgErr  error
		qdErr  error
		wg     sync.WaitGroup
		failed = func(what string, err error) int { fmt.Fprintf(os.Stderr, "testkit: %s: %v\n", what, err); return 1 }
	)
	wg.Go(func() {
		pg, pgErr = postgres.Run(ctx, postgresImage,
			postgres.WithDatabase(templateDB), postgres.WithUsername("rag"), postgres.WithPassword("rag"),
			postgres.BasicWaitStrategies())
	})
	wg.Go(func() { qd, qdErr = qdrant.Run(ctx, qdrantImage) })
	wg.Wait()
	defer func() { _ = testcontainers.TerminateContainer(pg) }()
	defer func() { _ = testcontainers.TerminateContainer(qd) }()
	if pgErr != nil {
		return failed("starting postgres", pgErr)
	}
	if qdErr != nil {
		return failed("starting qdrant", qdErr)
	}

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return failed("postgres dsn", err)
	}
	if err := migrateTemplate(ctx, dsn); err != nil {
		return failed("migrating template database", err)
	}
	shared.adminDSN, _ = url.Parse(dsn)
	shared.adminDSN.Path = "/postgres"
	if shared.qdrantURL, err = qd.RESTEndpoint(ctx); err != nil {
		return failed("qdrant endpoint", err)
	}
	if shared.tmpDir, err = os.MkdirTemp("", "testkit"); err != nil {
		return failed("temp dir", err)
	}
	defer os.RemoveAll(shared.tmpDir)
	return m.Run()
}

func migrateTemplate(ctx context.Context, dsn string) error {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	return migrations.Up(ctx, pool)
}

// NewDatabase returns the URL of a fresh database cloned from the migrated template.
func NewDatabase(t *testing.T) string {
	t.Helper()
	if shared.adminDSN == nil {
		t.Fatal("testkit: call testkit.Main from TestMain")
	}
	ctx := context.Background()
	name := fmt.Sprintf("test_%d", shared.dbSeq.Add(1))
	shared.createMu.Lock()
	defer shared.createMu.Unlock()
	conn, err := pgx.Connect(ctx, shared.adminDSN.String())
	if err != nil {
		t.Fatalf("testkit: connecting to postgres: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, templateDB)); err != nil {
		t.Fatalf("testkit: creating database: %v", err)
	}
	u := *shared.adminDSN
	u.Path = "/" + name
	return u.String()
}

// NewPool returns a pool on a fresh database, for tests below the HTTP seam (jobs).
func NewPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), NewDatabase(t))
	if err != nil {
		t.Fatalf("testkit: opening pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// App is one running server binary with its own database.
type App struct {
	URL         string
	DatabaseURL string // for fault injection; assert on what clients observe, not on rows
	QdrantURL   string // for checking that vectors are created and cleaned up
	OpenAI      *FakeOpenAI
	stop        func() error
	env         []string
}

// Stop sends SIGTERM and waits for the binary to exit, returning its exit error
// (nil for a clean exit). Tests that don't call it get it at cleanup.
func (a *App) Stop() error { return a.stop() }

// NewApp starts the real server binary on its own database and files volume, with env
// ("KEY=value") added to its environment, and waits until it serves.
func NewApp(t *testing.T, env ...string) *App {
	t.Helper()
	return start(t, NewDatabase(t), append([]string{"FILES_PATH=" + t.TempDir()}, env...))
}

// Restart stops the App and starts a new binary on the same database, with env
// ("KEY=value") overriding the App's environment. The new App has its own fake server.
func (a *App) Restart(t *testing.T, env ...string) *App {
	t.Helper()
	if err := a.Stop(); err != nil {
		t.Fatalf("testkit: stopping app: %v", err)
	}
	return start(t, a.DatabaseURL, slices.Concat(a.env, env))
}

// SetupAdmin creates the first Admin and returns a client logged in as them.
func (a *App) SetupAdmin(t *testing.T) *http.Client {
	t.Helper()
	c := a.Client()
	res, body := a.Call(t, c, "POST", "/api/setup", map[string]string{"email": "admin@example.com", "password": "correct horse battery"})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("testkit: setup: %d %s", res.StatusCode, body)
	}
	return c
}

// NewMember creates an active Member through an Admin's client and returns a client logged in as them.
func (a *App) NewMember(t *testing.T, admin *http.Client, email string) *http.Client {
	t.Helper()
	creds := map[string]any{"email": email, "password": "member horse battery"}
	if res, body := a.Call(t, admin, "POST", "/api/users", map[string]any{"email": email, "password": creds["password"], "role": "member"}); res.StatusCode != http.StatusCreated {
		t.Fatalf("testkit: creating member %s: %d %s", email, res.StatusCode, body)
	}
	c := a.Client()
	if res, body := a.Call(t, c, "POST", "/api/auth/login", creds); res.StatusCode != http.StatusOK {
		t.Fatalf("testkit: logging in %s: %d %s", email, res.StatusCode, body)
	}
	return c
}

func start(t *testing.T, dsn string, env []string) *App {
	t.Helper()
	bin := Binary(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("testkit: picking a port: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close()

	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"DATABASE_URL="+dsn,
		"QDRANT_URL="+shared.qdrantURL,
		"LISTEN_ADDR="+addr,
		"COOKIE_SECURE=false",
		"MASTER_KEY="+MasterKey,
	)
	cmd.Env = append(cmd.Env, env...) // the last value of a key wins
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("testkit: starting server: %v", err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(exited) }()
	stop := sync.OnceValue(func() error {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
			return fmt.Errorf("server ignored SIGTERM for 30s:\n%s", out.String())
		}
		return waitErr
	})
	t.Cleanup(func() {
		_ = stop()
		if t.Failed() {
			t.Logf("server output:\n%s", out.String())
		}
	})

	app := &App{URL: "http://" + addr, DatabaseURL: dsn, QdrantURL: shared.qdrantURL, OpenAI: NewFakeOpenAI(t), stop: stop, env: env}
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case <-exited:
			t.Fatalf("testkit: server exited during startup:\n%s", out.String())
		default:
		}
		if res, err := http.Get(app.URL + "/api/setup"); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return app
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("testkit: server not ready after 20s:\n%s", out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Binary returns the path of the server binary, built once per test package.
func Binary(t *testing.T) string {
	shared.buildOnce.Do(func() {
		shared.binPath = filepath.Join(shared.tmpDir, "server")
		out, err := exec.Command("go", "build", "-o", shared.binPath, "rag-assistant/server/cmd/server").CombinedOutput()
		if err != nil {
			shared.buildErr = fmt.Errorf("%v\n%s", err, out)
		}
	})
	if shared.buildErr != nil {
		t.Fatalf("testkit: building server: %v", shared.buildErr)
	}
	return shared.binPath
}

// Client returns an HTTP client with its own cookie jar: one browser.
func (a *App) Client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 30 * time.Second}
}

// Call sends body as JSON (nil sends none) and returns the response with its body read.
func (a *App) Call(t *testing.T, c *http.Client, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	res := a.Open(t, c, method, path, body)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading %s %s: %v", method, path, err)
	}
	return res, b
}

// Open is Call without reading the body, for streams; the caller closes it.
func (a *App) Open(t *testing.T, c *http.Client, method, path string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encoding request: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.URL+path, r)
	if err != nil {
		t.Fatalf("building request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return res
}

// Upload posts data as a multipart/form-data part named file with the given filename.
func (a *App) Upload(t *testing.T, c *http.Client, path, filename string, data []byte) (*http.Response, []byte) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	w, err := mw.CreateFormFile("file", filename)
	if err == nil {
		_, err = w.Write(data)
	}
	if err == nil {
		err = mw.Close()
	}
	if err != nil {
		t.Fatalf("building multipart body: %v", err)
	}
	res, err := c.Post(a.URL+path, mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading POST %s: %v", path, err)
	}
	return res, b
}

// Event is one Server-Sent Event.
type Event struct {
	Name string
	Data json.RawMessage
}

// SSE reads Server-Sent Events from a stream one at a time.
type SSE struct{ sc *bufio.Scanner }

func NewSSE(r io.Reader) *SSE {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	return &SSE{sc}
}

// Next returns the next event, or io.EOF when the stream ends.
func (s *SSE) Next() (Event, error) {
	var ev Event
	for s.sc.Scan() {
		line := s.sc.Text()
		switch {
		case line == "" && (ev.Name != "" || ev.Data != nil):
			return ev, nil
		case strings.HasPrefix(line, "event:"):
			ev.Name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			ev.Data = append(ev.Data, strings.TrimSpace(strings.TrimPrefix(line, "data:"))...)
		}
	}
	if err := s.sc.Err(); err != nil {
		return ev, err
	}
	return ev, io.EOF
}

// All reads the rest of the stream.
func (s *SSE) All(t *testing.T) []Event {
	t.Helper()
	var out []Event
	for {
		ev, err := s.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("reading SSE: %v", err)
		}
		out = append(out, ev)
	}
}

// Decode unmarshals a JSON response body, failing the test on error.
func Decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return v
}

// Docx returns a minimal .docx whose word/document.xml body is body (WordprocessingML;
// the `w:`, `mc:`, `r:`, `a:` (DrawingML) and `v:` (VML) prefixes are declared), plus a
// header part holding "HEADER TEXT". parts adds more zip parts by name, such as
// "word/_rels/document.xml.rels" and "word/media/image1.png".
func Docx(t *testing.T, body string, parts ...map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`),
		"word/document.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
			`xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
			`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:v="urn:schemas-microsoft-com:vml"><w:body>` + body + `</w:body></w:document>`),
		"word/header1.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:p><w:r><w:t>HEADER TEXT</w:t></w:r></w:p></w:hdr>`),
	}
	for _, p := range parts {
		maps.Copy(files, p)
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err == nil {
			_, err = w.Write(content)
		}
		if err != nil {
			t.Fatalf("testkit: building docx: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("testkit: building docx: %v", err)
	}
	return buf.Bytes()
}

// PNG returns a w×h PNG filled with one colour picked by seed, so different seeds give
// different bytes.
func PNG(t *testing.T, w, h int, seed int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	c := color.RGBA{uint8(seed), uint8(seed >> 8), uint8(seed >> 16), 255}
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("testkit: encoding png: %v", err)
	}
	return buf.Bytes()
}

// Eventually polls cond every 50ms until it holds, failing the test with what after 20s.
// Use it to wait for background jobs, e.g. a Document reaching `ready`.
func Eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not within 20s: %s", what)
		}
	}
}
