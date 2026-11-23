package auth_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const password = "correct horse battery"

func creds(email string) map[string]string {
	return map[string]string{"email": email, "password": password}
}

func setupAdmin(t *testing.T, app *testkit.App) *http.Client {
	t.Helper()
	c := app.Client()
	res, body := app.Call(t, c, "POST", "/api/setup", creds("admin@example.com"))
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("setup: %d %s", res.StatusCode, body)
	}
	return c
}

func sessionCookie(t *testing.T, res *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range res.Cookies() {
		if c.Name == "rag_session" {
			return c
		}
	}
	t.Fatalf("no rag_session cookie in %v", res.Header.Values("Set-Cookie"))
	return nil
}

func errorCode(t *testing.T, body []byte) string {
	t.Helper()
	e := testkit.Decode[httpapi.Error](t, body)
	if e.Error.RequestId == "" {
		t.Errorf("error body has no request_id: %s", body)
	}
	return e.Error.Code
}

func TestSetup_FirstUserBecomesAdminAndIsLoggedIn(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	c := app.Client()

	_, body := app.Call(t, c, "GET", "/api/setup", nil)
	if !testkit.Decode[httpapi.SetupStatus](t, body).SetupRequired {
		t.Fatalf("fresh instance should require setup: %s", body)
	}

	res, body := app.Call(t, c, "POST", "/api/setup", creds("Admin@Example.com"))
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("setup: want 201, got %d %s", res.StatusCode, body)
	}
	u := testkit.Decode[httpapi.User](t, body)
	if u.Role != httpapi.Admin || u.Email != "admin@example.com" {
		t.Errorf("want admin admin@example.com, got %+v", u)
	}
	cookie := sessionCookie(t, res)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Errorf("session cookie must be httpOnly, SameSite=Lax, Path=/: %s", res.Header.Get("Set-Cookie"))
	}

	res, body = app.Call(t, c, "GET", "/api/auth/me", nil)
	if res.StatusCode != http.StatusOK || testkit.Decode[httpapi.User](t, body).Id != u.Id {
		t.Errorf("me after setup: %d %s", res.StatusCode, body)
	}

	_, body = app.Call(t, c, "GET", "/api/setup", nil)
	if testkit.Decode[httpapi.SetupStatus](t, body).SetupRequired {
		t.Errorf("setup still required after the first Admin: %s", body)
	}
}

func TestSetup_RefusedOnceAUserExists(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	setupAdmin(t, app)

	res, body := app.Call(t, app.Client(), "POST", "/api/setup", creds("intruder@example.com"))
	if res.StatusCode != http.StatusConflict || errorCode(t, body) != "already_set_up" {
		t.Fatalf("want 409 already_set_up, got %d %s", res.StatusCode, body)
	}
	if len(res.Cookies()) != 0 {
		t.Errorf("refused setup must not set a cookie")
	}
}

func TestSetup_ConcurrentRequestsCreateOneAdmin(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)

	const n = 5
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			res, _ := app.Call(t, app.Client(), "POST", "/api/setup", creds(strings.Repeat("a", i+1)+"@example.com"))
			codes[i] = res.StatusCode
		})
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c != http.StatusConflict {
			t.Errorf("unexpected status %d", c)
		}
	}
	if created != 1 {
		t.Fatalf("want exactly one 201, got %v", codes)
	}
}

func TestSetup_ListsEveryInvalidFieldAtOnce(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	c := app.Client()

	cases := []struct {
		name string
		body map[string]any
		want map[string]string // field -> code
	}{
		{"bad values and unknown field", map[string]any{"email": "not-an-email", "password": "short", "role": "admin"},
			map[string]string{"email": "invalid_format", "password": "too_short", "role": "unknown_field"}},
		{"missing fields", map[string]any{},
			map[string]string{"email": "required", "password": "required"}},
		{"wrong type", map[string]any{"email": 42, "password": password},
			map[string]string{"email": "invalid_type"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, body := app.Call(t, c, "POST", "/api/setup", tc.body)
			if res.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("want 422, got %d %s", res.StatusCode, body)
			}
			got := map[string]string{}
			for _, e := range testkit.Decode[httpapi.ValidationErrors](t, body).Errors {
				got[e.Field] = e.Code
			}
			for f, code := range tc.want {
				if got[f] != code {
					t.Errorf("field %q: want %q, got %q (all: %s)", f, code, got[f], body)
				}
			}
			if len(got) != len(tc.want) {
				t.Errorf("want %d errors, got %s", len(tc.want), body)
			}
		})
	}

	_, body := app.Call(t, c, "GET", "/api/setup", nil)
	if !testkit.Decode[httpapi.SetupStatus](t, body).SetupRequired {
		t.Errorf("an invalid setup must not create a User")
	}
}

func TestLogin_SetsSessionCookieThatAuthenticates(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	setupAdmin(t, app)
	c := app.Client()

	res, body := app.Call(t, c, "POST", "/api/auth/login", creds("ADMIN@example.com"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login: want 200, got %d %s", res.StatusCode, body)
	}
	if cookie := sessionCookie(t, res); !cookie.HttpOnly || cookie.MaxAge <= 0 {
		t.Errorf("want a persistent httpOnly cookie, got %s", res.Header.Get("Set-Cookie"))
	}
	res, body = app.Call(t, c, "GET", "/api/auth/me", nil)
	if res.StatusCode != http.StatusOK || testkit.Decode[httpapi.User](t, body).Email != "admin@example.com" {
		t.Errorf("me after login: %d %s", res.StatusCode, body)
	}
}

func TestLogin_WrongPasswordOrUnknownEmailIs401(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	setupAdmin(t, app)

	for _, body := range []map[string]string{
		{"email": "admin@example.com", "password": "wrong password!"},
		{"email": "nobody@example.com", "password": password},
	} {
		res, b := app.Call(t, app.Client(), "POST", "/api/auth/login", body)
		if res.StatusCode != http.StatusUnauthorized || errorCode(t, b) != "invalid_credentials" {
			t.Errorf("%s: want 401 invalid_credentials, got %d %s", body["email"], res.StatusCode, b)
		}
		if len(res.Cookies()) != 0 {
			t.Errorf("failed login must not set a cookie")
		}
	}
}

func TestLogout_ClearsCookieAndEndsSession(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	setupAdmin(t, app)
	c := app.Client()
	res, _ := app.Call(t, c, "POST", "/api/auth/login", creds("admin@example.com"))
	stolen := sessionCookie(t, res)

	res, body := app.Call(t, c, "POST", "/api/auth/logout", nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("logout: want 204, got %d %s", res.StatusCode, body)
	}
	if cleared := sessionCookie(t, res); cleared.MaxAge >= 0 || cleared.Value != "" {
		t.Errorf("logout must expire the cookie, got %s", res.Header.Get("Set-Cookie"))
	}
	if res, _ := app.Call(t, c, "GET", "/api/auth/me", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("me after logout: want 401, got %d", res.StatusCode)
	}

	// The old token is dead on the server too, not just dropped by the browser.
	req, _ := http.NewRequest("GET", app.URL+"/api/auth/me", nil)
	req.AddCookie(stolen)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("replayed token after logout: want 401, got %d", res.StatusCode)
	}

	// Logging out again without a session still succeeds.
	if res, _ := app.Call(t, c, "POST", "/api/auth/logout", nil); res.StatusCode != http.StatusNoContent {
		t.Errorf("second logout: want 204, got %d", res.StatusCode)
	}
}

func TestProtectedEndpoint_Is401WithoutAValidSession(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	setupAdmin(t, app)

	res, body := app.Call(t, app.Client(), "GET", "/api/auth/me", nil)
	if res.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthenticated" {
		t.Errorf("no cookie: want 401 unauthenticated, got %d %s", res.StatusCode, body)
	}

	req, _ := http.NewRequest("GET", app.URL+"/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "rag_session", Value: "forged"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("forged cookie: want 401, got %d", res.StatusCode)
	}
}

func TestSetup_SessionFailureLeavesTheInstanceUnclaimed(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	// Fault injection: make every session insert fail.
	conn, err := pgx.Connect(context.Background(), app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), `ALTER TABLE sessions ADD CONSTRAINT fault CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}

	c := app.Client()
	res, body := app.Call(t, c, "POST", "/api/setup", creds("admin@example.com"))
	if res.StatusCode != http.StatusInternalServerError || errorCode(t, body) != "internal" {
		t.Fatalf("want 500 internal, got %d %s", res.StatusCode, body)
	}
	_, body = app.Call(t, c, "GET", "/api/setup", nil)
	if !testkit.Decode[httpapi.SetupStatus](t, body).SetupRequired {
		t.Errorf("an Admin without a session must not be committed: %s", body)
	}

	if _, err := conn.Exec(context.Background(), `ALTER TABLE sessions DROP CONSTRAINT fault`); err != nil {
		t.Fatal(err)
	}
	if res, body := app.Call(t, c, "POST", "/api/setup", creds("admin@example.com")); res.StatusCode != http.StatusCreated {
		t.Errorf("setup after the fault clears: want 201, got %d %s", res.StatusCode, body)
	}
}
