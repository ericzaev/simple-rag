package auth_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

func createUser(t *testing.T, app *testkit.App, admin *http.Client, body map[string]any) httpapi.CreatedUser {
	t.Helper()
	res, b := app.Call(t, admin, "POST", "/api/users", body)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create user %v: want 201, got %d %s", body, res.StatusCode, b)
	}
	return testkit.Decode[httpapi.CreatedUser](t, b)
}

// newMember creates a Member with a password and returns a client logged in as them.
func newMember(t *testing.T, app *testkit.App, admin *http.Client, email string) (httpapi.User, *http.Client) {
	t.Helper()
	u := createUser(t, app, admin, map[string]any{"email": email, "role": "member", "password": password}).User
	return u, login(t, app, email)
}

func login(t *testing.T, app *testkit.App, email string) *http.Client {
	t.Helper()
	c := app.Client()
	if res, b := app.Call(t, c, "POST", "/api/auth/login", creds(email)); res.StatusCode != http.StatusOK {
		t.Fatalf("login %s: want 200, got %d %s", email, res.StatusCode, b)
	}
	return c
}

func patchUser(t *testing.T, app *testkit.App, c *http.Client, id uuid.UUID, body map[string]any) (int, []byte) {
	t.Helper()
	res, b := app.Call(t, c, "PATCH", "/api/users/"+id.String(), body)
	return res.StatusCode, b
}

func listAll(t *testing.T, app *testkit.App, admin *http.Client) []httpapi.User {
	t.Helper()
	res, b := app.Call(t, admin, "GET", "/api/users?limit=200", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list users: %d %s", res.StatusCode, b)
	}
	return testkit.Decode[httpapi.UserPage](t, b).Items
}

func me(t *testing.T, app *testkit.App, c *http.Client) int {
	t.Helper()
	res, _ := app.Call(t, c, "GET", "/api/auth/me", nil)
	return res.StatusCode
}

func TestCreateUser_WithPasswordIsActiveAndCanLogIn(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)

	created := createUser(t, app, admin, map[string]any{"email": "Bob@Example.com", "role": "member", "password": password})
	if created.Invite != nil {
		t.Errorf("a User with a password needs no invite: %+v", created.Invite)
	}
	u := created.User
	if u.Email != "bob@example.com" || u.Role != httpapi.Member || u.Status != httpapi.UserStatusActive || u.LastLoginAt != nil {
		t.Errorf("want active member bob@example.com, never logged in; got %+v", u)
	}

	bob := login(t, app, "bob@example.com")
	res, b := app.Call(t, bob, "GET", "/api/auth/me", nil)
	if got := testkit.Decode[httpapi.User](t, b); res.StatusCode != http.StatusOK || got.Id != u.Id || got.LastLoginAt == nil {
		t.Errorf("me as bob: want bob with last_login_at set, got %d %s", res.StatusCode, b)
	}

	res, b = app.Call(t, admin, "POST", "/api/users", map[string]any{"email": "BOB@example.com", "role": "admin", "password": password})
	if res.StatusCode != http.StatusConflict || errorCode(t, b) != "email_taken" || testkit.Decode[httpapi.Error](t, b).Error.ExistingId == nil ||
		*testkit.Decode[httpapi.Error](t, b).Error.ExistingId != u.Id {
		t.Errorf("duplicate email: want 409 email_taken with existing_id %s, got %d %s", u.Id, res.StatusCode, b)
	}
}

func TestCreateUser_ListsEveryInvalidFieldAtOnce(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)

	res, b := app.Call(t, admin, "POST", "/api/users", map[string]any{"email": "nope", "role": "owner", "password": "short", "name": "x"})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d %s", res.StatusCode, b)
	}
	got := map[string]string{}
	for _, e := range testkit.Decode[httpapi.ValidationErrors](t, b).Errors {
		got[e.Field] = e.Code
	}
	want := map[string]string{"email": "invalid_format", "role": "invalid_option", "password": "too_short", "name": "unknown_field"}
	for f, code := range want {
		if got[f] != code {
			t.Errorf("field %q: want %q, got %q (all: %s)", f, code, got[f], b)
		}
	}
}

func TestInvite_LinkSetsPasswordActivatesAndLogsIn(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)

	created := createUser(t, app, admin, map[string]any{"email": "carol@example.com", "role": "admin"})
	if created.User.Status != httpapi.UserStatusInvited || created.Invite == nil {
		t.Fatalf("want an invited User with an invite link, got %+v", created)
	}
	inv := created.Invite
	token, ok := strings.CutPrefix(inv.Path, "/invite#")
	if !ok || len(token) < 20 {
		t.Fatalf("invite path must be /invite#<token>, got %q", inv.Path)
	}
	if d := time.Until(inv.ExpiresAt); d < 7*24*time.Hour-time.Hour || d > 7*24*time.Hour+time.Hour {
		t.Errorf("invite must expire in 7 days, expires in %s", d)
	}

	// The link is shown once: nothing else returns the token.
	res, b := app.Call(t, admin, "GET", "/api/users", nil)
	if strings.Contains(string(b), token) {
		t.Errorf("the user list leaks the invite token: %s", b)
	}
	// An invited User has no password to log in with.
	if res, b = app.Call(t, app.Client(), "POST", "/api/auth/login", map[string]string{"email": "carol@example.com", "password": password}); res.StatusCode != http.StatusUnauthorized || errorCode(t, b) != "invalid_credentials" {
		t.Errorf("login before accepting: want 401 invalid_credentials, got %d %s", res.StatusCode, b)
	}

	res, b = app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": token, "password": "short"})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("short password: want 422, got %d %s", res.StatusCode, b)
	}

	carol := app.Client()
	res, b = app.Call(t, carol, "POST", "/api/auth/accept-invite", map[string]string{"token": token, "password": password})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("accept invite: want 200, got %d %s", res.StatusCode, b)
	}
	u := testkit.Decode[httpapi.User](t, b)
	if u.Status != httpapi.UserStatusActive || u.Role != httpapi.Admin || u.LastLoginAt == nil {
		t.Errorf("want an active Admin who has just logged in, got %+v", u)
	}
	sessionCookie(t, res)
	if code := me(t, app, carol); code != http.StatusOK {
		t.Errorf("me after accepting: want 200, got %d", code)
	}
	login(t, app, "carol@example.com")

	res, b = app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": token, "password": "another long password"})
	if res.StatusCode != http.StatusConflict || errorCode(t, b) != "invite_used" {
		t.Errorf("second use: want 409 invite_used, got %d %s", res.StatusCode, b)
	}
	if len(res.Cookies()) != 0 {
		t.Errorf("a refused invite must not set a cookie")
	}
	res, b = app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": "made-up", "password": password})
	if res.StatusCode != http.StatusNotFound || errorCode(t, b) != "invite_invalid" {
		t.Errorf("unknown token: want 404 invite_invalid, got %d %s", res.StatusCode, b)
	}
}

func TestInvite_ExpiredOrRevokedLinkIsRefused(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	expired := createUser(t, app, admin, map[string]any{"email": "late@example.com", "role": "member"})
	revoked := createUser(t, app, admin, map[string]any{"email": "gone@example.com", "role": "member"})

	// Fault injection: time travel past the expiry.
	conn, err := pgx.Connect(context.Background(), app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), `UPDATE users SET invite_expires_at = now() - interval '1 second' WHERE id = $1`, expired.User.Id); err != nil {
		t.Fatal(err)
	}
	if code, b := patchUser(t, app, admin, revoked.User.Id, map[string]any{"status": "deactivated"}); code != http.StatusOK {
		t.Fatalf("deactivate invited user: %d %s", code, b)
	}

	for _, tc := range []struct {
		name   string
		inv    *httpapi.Invite
		status int
		code   string
	}{
		{"expired", expired.Invite, http.StatusGone, "invite_expired"},
		{"deactivated", revoked.Invite, http.StatusNotFound, "invite_invalid"},
	} {
		token := strings.TrimPrefix(tc.inv.Path, "/invite#")
		res, b := app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": token, "password": password})
		if res.StatusCode != tc.status || errorCode(t, b) != tc.code {
			t.Errorf("%s: want %d %s, got %d %s", tc.name, tc.status, tc.code, res.StatusCode, b)
		}
	}

	// Reactivating a User who never accepted returns them to invited, and the link works again.
	code, b := patchUser(t, app, admin, revoked.User.Id, map[string]any{"status": "active"})
	if code != http.StatusOK || testkit.Decode[httpapi.User](t, b).Status != httpapi.UserStatusInvited {
		t.Errorf("reactivate never-accepted user: want 200 invited, got %d %s", code, b)
	}
	token := strings.TrimPrefix(revoked.Invite.Path, "/invite#")
	if res, b := app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": token, "password": password}); res.StatusCode != http.StatusOK {
		t.Errorf("accept after reactivation: want 200, got %d %s", res.StatusCode, b)
	}
}

func TestRegenerateInvite_OldLinkStopsWorkingAndNewOneWorks(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	created := createUser(t, app, admin, map[string]any{"email": "dan@example.com", "role": "member"})
	oldToken := strings.TrimPrefix(created.Invite.Path, "/invite#")
	path := "/api/users/" + created.User.Id.String() + "/invite"

	res, b := app.Call(t, admin, "POST", path, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("regenerate: want 200, got %d %s", res.StatusCode, b)
	}
	inv := testkit.Decode[httpapi.Invite](t, b)
	newToken, ok := strings.CutPrefix(inv.Path, "/invite#")
	if !ok || newToken == oldToken {
		t.Fatalf("want a new /invite#<token> path, got %q", inv.Path)
	}
	if d := time.Until(inv.ExpiresAt); d < 7*24*time.Hour-time.Hour || d > 7*24*time.Hour+time.Hour {
		t.Errorf("new invite must expire in 7 days, expires in %s", d)
	}

	res, b = app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": oldToken, "password": password})
	if res.StatusCode != http.StatusNotFound || errorCode(t, b) != "invite_invalid" {
		t.Errorf("old link: want 404 invite_invalid, got %d %s", res.StatusCode, b)
	}
	res, b = app.Call(t, app.Client(), "POST", "/api/auth/accept-invite", map[string]string{"token": newToken, "password": password})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("new link: want 200, got %d %s", res.StatusCode, b)
	}

	// Now active: no more invites. Same for an unknown User.
	if res, b := app.Call(t, admin, "POST", path, nil); res.StatusCode != http.StatusConflict || errorCode(t, b) != "not_invited" {
		t.Errorf("active user: want 409 not_invited, got %d %s", res.StatusCode, b)
	}
	if res, b := app.Call(t, admin, "POST", "/api/users/"+uuid.NewString()+"/invite", nil); res.StatusCode != http.StatusNotFound || errorCode(t, b) != "not_found" {
		t.Errorf("unknown user: want 404 not_found, got %d %s", res.StatusCode, b)
	}
}

func TestUpdateUser_ChangingRoleTakesEffectOnTheNextRequest(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	bob, bobC := newMember(t, app, admin, "bob@example.com")

	if res, _ := app.Call(t, bobC, "GET", "/api/users", nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("member listing users: want 403, got %d", res.StatusCode)
	}
	code, b := patchUser(t, app, admin, bob.Id, map[string]any{"role": "admin"})
	if code != http.StatusOK || testkit.Decode[httpapi.User](t, b).Role != httpapi.Admin {
		t.Fatalf("promote: want 200 admin, got %d %s", code, b)
	}
	if res, b := app.Call(t, bobC, "GET", "/api/users", nil); res.StatusCode != http.StatusOK {
		t.Errorf("promoted Admin listing users with the same session: want 200, got %d %s", res.StatusCode, b)
	}
	if code, b := patchUser(t, app, admin, bob.Id, map[string]any{"role": "member"}); code != http.StatusOK {
		t.Fatalf("demote: %d %s", code, b)
	}
	if res, _ := app.Call(t, bobC, "GET", "/api/users", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("demoted Member listing users: want 403, got %d", res.StatusCode)
	}

	if code, b := patchUser(t, app, admin, uuid.New(), map[string]any{"role": "member"}); code != http.StatusNotFound || errorCode(t, b) != "not_found" {
		t.Errorf("unknown user: want 404 not_found, got %d %s", code, b)
	}
	if code, b := patchUser(t, app, admin, bob.Id, map[string]any{}); code != http.StatusUnprocessableEntity {
		t.Errorf("empty patch: want 422, got %d %s", code, b)
	}
}

func TestUpdateUser_DeactivationEndsSessionsAndBlocksLogin(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	bob, bobC := newMember(t, app, admin, "bob@example.com")
	bobC2 := login(t, app, "bob@example.com")

	code, b := patchUser(t, app, admin, bob.Id, map[string]any{"status": "deactivated"})
	if code != http.StatusOK || testkit.Decode[httpapi.User](t, b).Status != httpapi.UserStatusDeactivated {
		t.Fatalf("deactivate: want 200 deactivated, got %d %s", code, b)
	}
	for i, c := range []*http.Client{bobC, bobC2} {
		if code := me(t, app, c); code != http.StatusUnauthorized {
			t.Errorf("session %d after deactivation: want 401, got %d", i, code)
		}
	}
	res, b := app.Call(t, app.Client(), "POST", "/api/auth/login", creds("bob@example.com"))
	if res.StatusCode != http.StatusUnauthorized || errorCode(t, b) != "invalid_credentials" {
		t.Errorf("deactivated login: want 401 invalid_credentials, got %d %s", res.StatusCode, b)
	}

	if code, b := patchUser(t, app, admin, bob.Id, map[string]any{"status": "active"}); code != http.StatusOK || testkit.Decode[httpapi.User](t, b).Status != httpapi.UserStatusActive {
		t.Fatalf("reactivate: want 200 active, got %d %s", code, b)
	}
	if code := me(t, app, login(t, app, "bob@example.com")); code != http.StatusOK {
		t.Errorf("reactivated User: want 200, got %d", code)
	}
	if code := me(t, app, bobC); code != http.StatusUnauthorized {
		t.Errorf("an old session stays dead after reactivation, got %d", code)
	}
}

func TestUpdateUser_SeesAnInviteAcceptedWhileItWaits(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	dan := createUser(t, app, admin, map[string]any{"email": "dan@example.com", "role": "member"}).User
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	watcher, err := pgx.Connect(ctx, app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close(ctx)

	// Fault injection: an invite acceptance caught mid-transaction, holding Dan's row.
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = 'x', status = 'active' WHERE id = $1`, dan.Id); err != nil {
		t.Fatal(err)
	}
	type result struct {
		code int
		body []byte
	}
	done := make(chan result, 1)
	go func() {
		c, b := patchUser(t, app, admin, dan.Id, map[string]any{"role": "admin"})
		done <- result{c, b}
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var waiting int
		if err := watcher.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the PATCH never waited on Dan's row")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	r := <-done
	u := testkit.Decode[httpapi.User](t, r.body)
	if r.code != http.StatusOK || u.Role != httpapi.Admin || u.Status != httpapi.UserStatusActive {
		t.Errorf("want 200 active admin (role changed, acceptance kept), got %d %s", r.code, r.body)
	}
}

func TestUpdateUser_LastActiveAdminCannotBeDemotedOrDeactivated(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	self := testkit.Decode[httpapi.User](t, func() []byte { _, b := app.Call(t, admin, "GET", "/api/auth/me", nil); return b }())

	for _, body := range []map[string]any{{"role": "member"}, {"status": "deactivated"}, {"role": "member", "status": "deactivated"}} {
		if code, b := patchUser(t, app, admin, self.Id, body); code != http.StatusConflict || errorCode(t, b) != "last_admin" {
			t.Errorf("%v on the only Admin: want 409 last_admin, got %d %s", body, code, b)
		}
	}
	// A deactivated or invited Admin doesn't count.
	invited := createUser(t, app, admin, map[string]any{"email": "inv@example.com", "role": "admin"}).User
	if code, b := patchUser(t, app, admin, self.Id, map[string]any{"role": "member"}); code != http.StatusConflict {
		t.Errorf("an invited Admin is not an active Admin: want 409, got %d %s", code, b)
	}
	if code, b := patchUser(t, app, admin, invited.Id, map[string]any{"role": "member"}); code != http.StatusOK {
		t.Errorf("demoting an invited Admin: want 200, got %d %s", code, b)
	}
	// With a second active Admin, the first may step down, and then the second is the last.
	other := createUser(t, app, admin, map[string]any{"email": "other@example.com", "role": "admin", "password": password}).User
	if code, b := patchUser(t, app, admin, self.Id, map[string]any{"role": "member"}); code != http.StatusOK {
		t.Fatalf("demote self with another Admin present: want 200, got %d %s", code, b)
	}
	otherC := login(t, app, "other@example.com")
	if code, b := patchUser(t, app, otherC, other.Id, map[string]any{"status": "deactivated"}); code != http.StatusConflict || errorCode(t, b) != "last_admin" {
		t.Errorf("deactivate the remaining Admin: want 409 last_admin, got %d %s", code, b)
	}
	if code, b := patchUser(t, app, otherC, other.Id, map[string]any{"role": "admin"}); code != http.StatusOK {
		t.Errorf("a no-op patch on the last Admin is fine, got %d %s", code, b)
	}
}

func TestUpdateUser_ConcurrentSelfDemotionsLeaveOneActiveAdmin(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	const n = 4
	admins := []*http.Client{admin}
	ids := []uuid.UUID{testkit.Decode[httpapi.User](t, func() []byte { _, b := app.Call(t, admin, "GET", "/api/auth/me", nil); return b }()).Id}
	for i := range n - 1 {
		email := fmt.Sprintf("a%d@example.com", i)
		ids = append(ids, createUser(t, app, admin, map[string]any{"email": email, "role": "admin", "password": password}).User.Id)
		admins = append(admins, login(t, app, email))
	}

	// Every Admin steps down at once, half by demotion and half by deactivation.
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i, id := range ids {
		body := map[string]any{"role": "member"}
		if i%2 == 1 {
			body = map[string]any{"status": "deactivated"}
		}
		wg.Go(func() { codes[i], _ = patchUser(t, app, admins[i], id, body) })
	}
	wg.Wait()

	ok, refused := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			refused++
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if ok != n-1 || refused != 1 {
		t.Fatalf("want %d steps down and 1 last_admin refusal, got %v", n-1, codes)
	}
	last := admins[slices.Index(codes, http.StatusConflict)]
	active := 0
	for _, u := range listAll(t, app, last) {
		if u.Role == httpapi.Admin && u.Status == httpapi.UserStatusActive {
			active++
		}
	}
	if active != 1 {
		t.Errorf("want exactly one active Admin left, got %d", active)
	}
}

func TestListUsers_PagesByCursor(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	for i := range 4 {
		createUser(t, app, admin, map[string]any{"email": fmt.Sprintf("u%d@example.com", i), "role": "member"})
	}

	var emails []string
	path := "/api/users?limit=2"
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("pagination never ends")
		}
		res, b := app.Call(t, admin, "GET", path, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("list: %d %s", res.StatusCode, b)
		}
		page := testkit.Decode[httpapi.UserPage](t, b)
		if len(page.Items) > 2 {
			t.Fatalf("page over the limit: %s", b)
		}
		for _, u := range page.Items {
			emails = append(emails, u.Email)
		}
		if page.NextCursor == nil {
			break
		}
		path = "/api/users?limit=2&cursor=" + page.NextCursor.String()
	}
	want := "admin@example.com u0@example.com u1@example.com u2@example.com u3@example.com"
	if got := strings.Join(emails, " "); got != want {
		t.Errorf("want %q oldest first, got %q", want, got)
	}
}

// fill builds a request body from the property names an operation accepts, so
// each endpoint gets its best shot at creating a User.
// ponytail: guesses values by property name; extend the map when a new user-ish field appears.
func fill(op *openapi3.Operation) map[string]any {
	if op.RequestBody == nil {
		return nil
	}
	guess := map[string]any{"email": "intruder@example.com", "password": password, "role": "admin", "token": "x", "status": "active"}
	body := map[string]any{}
	for _, mt := range op.RequestBody.Value.Content {
		for name := range mt.Schema.Value.Properties {
			if v, ok := guess[name]; ok {
				body[name] = v
			}
		}
	}
	return body
}

type operation struct {
	method, path string
	op           *openapi3.Operation
	adminOnly    bool
}

// operations lists every operation in the contract with the role it requires.
func operations(t *testing.T) []operation {
	t.Helper()
	spec, err := httpapi.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	var out []operation
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			security := spec.Security
			if op.Security != nil {
				security = *op.Security
			}
			session := slices.ContainsFunc(security, func(req openapi3.SecurityRequirement) bool { _, ok := req["cookieAuth"]; return ok })
			admin := session && op.Extensions["x-access"] != "any-session"
			concrete := strings.NewReplacer("{id}", uuid.NewString()).Replace(path)
			out = append(out, operation{method, concrete, op, admin})
		}
	}
	return out
}

func TestMember_Gets403OnEveryAdminEndpoint(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	_, member := newMember(t, app, admin, "bob@example.com")

	checked := 0
	for _, o := range operations(t) {
		if !o.adminOnly {
			continue
		}
		checked++
		res, b := app.Call(t, member, o.method, o.path, fill(o.op))
		if res.StatusCode != http.StatusForbidden || errorCode(t, b) != "forbidden" {
			t.Errorf("member %s %s: want 403 forbidden, got %d %s", o.method, o.path, res.StatusCode, b)
		}
	}
	if checked == 0 {
		t.Fatal("no admin-only operations in the contract")
	}
	if code := me(t, app, member); code != http.StatusOK {
		t.Errorf("/api/auth/me stays open to Members, got %d", code)
	}
	if n := len(listAll(t, app, admin)); n != 2 {
		t.Errorf("a Member created Users: want 2, got %d", n)
	}
}

func TestNoSelfRegistration_NoEndpointCreatesAUserWithoutAnAdminSession(t *testing.T) {
	t.Parallel()
	app := testkit.NewApp(t)
	admin := setupAdmin(t, app)
	newMember(t, app, admin, "bob@example.com")

	// Operations that may succeed without an Admin, none of which can create a User.
	harmless := []string{"GET /api/setup", "POST /api/auth/logout", "GET /api/auth/me", "GET /api/chat/apps"}
	for _, o := range operations(t) {
		// A fresh Member session per operation, since logout ends it.
		for who, c := range map[string]*http.Client{"anonymous": app.Client(), "member": login(t, app, "bob@example.com")} {
			res, b := app.Call(t, c, o.method, o.path, fill(o.op))
			if res.StatusCode < 300 && !slices.Contains(harmless, o.method+" "+o.path) {
				t.Errorf("%s %s %s succeeded: %d %s", who, o.method, o.path, res.StatusCode, b)
			}
		}
	}
	if n := len(listAll(t, app, admin)); n != 2 {
		t.Errorf("want only the Admin and the Member, got %d Users", n)
	}
	if res, _ := app.Call(t, app.Client(), "POST", "/api/auth/login", creds("intruder@example.com")); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("intruder can log in: %d", res.StatusCode)
	}
}
