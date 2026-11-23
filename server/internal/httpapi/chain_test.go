package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"rag-assistant/server/internal/auth"
)

// This drives the real apiChain over a one-operation spec: cookie-secured by
// default, admin-only for lack of `x-access`, with a required JSON body.
const protectedSpec = `
openapi: 3.0.3
info: {title: t, version: "1"}
security: [{cookieAuth: []}]
paths:
  /api/things:
    post:
      requestBody:
        required: true
        content:
          application/json:
            schema: {type: object, required: [name], properties: {name: {type: string}}}
      responses: {"204": {description: ok}}
components:
  securitySchemes:
    cookieAuth: {type: apiKey, in: cookie, name: rag_session}
`

func TestAPIChain_AuthenticatesAndAuthorizesBeforeValidatingTheBody(t *testing.T) {
	spec, err := openapi3.NewLoader().LoadFromData([]byte(protectedSpec))
	if err != nil {
		t.Fatal(err)
	}
	authenticate := func(_ context.Context, token string) (auth.User, error) {
		switch token {
		case "good":
			return auth.User{Email: "a@example.com", Role: auth.RoleAdmin}, nil
		case "member":
			return auth.User{Email: "m@example.com", Role: auth.RoleMember}, nil
		}
		return auth.User{}, auth.ErrUnauthenticated
	}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h, err := apiChain(spec, authenticate, nil, 50<<20, ok)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, cookie, body string
		status             int
		contains           string
	}{
		{"no session, invalid body", "", `{"name": 42}`, 401, `"unauthenticated"`},
		{"bad session, invalid body", "forged", `{}`, 401, `"unauthenticated"`},
		{"member session, invalid body", "member", `{"name": 42}`, 403, `"forbidden"`},
		{"session, invalid body", "good", `{"name": 42}`, 422, `"invalid_type"`},
		{"session, valid body", "good", `{"name": "x"}`, 204, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/things", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tc.cookie})
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("want %d containing %s, got %d %s", tc.status, tc.contains, rec.Code, rec.Body)
			}
		})
	}
}
