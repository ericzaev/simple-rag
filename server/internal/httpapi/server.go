// Package httpapi is the only package that knows HTTP. It routes /api and /v1 through
// the handlers generated from api/openapi.yaml and serves the embedded SPA everywhere else.
package httpapi

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/chat"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

const (
	sessionCookie = "rag_session"
	maxJSONBody   = 1 << 20
)

type Deps struct {
	Logger       *slog.Logger
	Auth         *auth.Service
	Providers    *provider.Service
	Knowledge    *knowledge.Service
	Apps         *apps.Service
	Chat         *chat.Service
	SPA          fs.FS // must hold index.html
	CookieSecure bool
	// MaxUploadBytes caps an uploaded file; the operations marked `x-upload-body` take it.
	MaxUploadBytes int64
}

// New returns the whole application handler: middleware, API and SPA.
func New(d Deps) (http.Handler, error) {
	spec, err := GetSwagger()
	if err != nil {
		return nil, fmt.Errorf("loading openapi spec: %w", err)
	}
	spa, err := spaHandler(d.SPA)
	if err != nil {
		return nil, err
	}

	s := &server{auth: d.Auth, providers: d.Providers, knowledge: d.Knowledge, apps: d.Apps, chat: d.Chat, cookieSecure: d.CookieSecure, maxUpload: d.MaxUploadBytes}
	strict := NewStrictHandlerWithOptions(s, []StrictMiddlewareFunc{withRequest}, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  func(w http.ResponseWriter, r *http.Request, err error) { writeError(w, r, badRequest(err)) },
		ResponseErrorHandlerFunc: writeError,
	})
	handlers := HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseRouter:       http.NewServeMux(),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) { writeError(w, r, badRequest(err)) },
	})
	api, err := apiChain(spec, d.Auth.Authenticate, d.MaxUploadBytes, handlers)
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	mux.Handle("/v1/", api)
	mux.Handle("/", spa)
	return chain(mux, withRequestID(d.Logger), accessLog, recoverPanics), nil
}

// apiChain puts the OpenAPI-driven links in front of the generated handlers, in
// this order: route lookup (404/405), session check (401), body limit, validation (422).
// Authentication comes before validation so an anonymous caller learns nothing about the body.
func apiChain(spec *openapi3.T, authenticate authenticateFunc, maxUpload int64, handlers http.Handler) (http.Handler, error) {
	spec.Servers = nil
	router, err := gorillamux.NewRouter(spec)
	if err != nil {
		return nil, fmt.Errorf("building openapi router: %w", err)
	}
	return chain(handlers, findRoute(router), requireSession(spec, authenticate), limitBody(maxUpload), validate), nil
}

// chain wraps h so that links[0] is the outermost.
func chain(h http.Handler, links ...func(http.Handler) http.Handler) http.Handler {
	for _, link := range slices.Backward(links) {
		h = link(h)
	}
	return h
}

type server struct {
	auth         *auth.Service
	providers    *provider.Service
	knowledge    *knowledge.Service
	apps         *apps.Service
	chat         *chat.Service
	cookieSecure bool
	maxUpload    int64
}

var _ StrictServerInterface = (*server)(nil)

type (
	routeKey         struct{}
	userKey          struct{}
	requestKey       struct{}
	authenticateFunc func(ctx context.Context, token string) (auth.User, error)
)

type matchedRoute struct {
	route  *routers.Route
	params map[string]string
}

// findRoute matches the request to an OpenAPI operation, answering 404/405 itself.
func findRoute(router routers.Router) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			route, params, err := router.FindRoute(r)
			if err != nil {
				writeError(w, r, routeError(err))
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), routeKey{}, matchedRoute{route, params})))
		})
	}
}

func routeFrom(ctx context.Context) matchedRoute {
	m, _ := ctx.Value(routeKey{}).(matchedRoute)
	return m
}

// requireSession authenticates every operation the spec secures with cookieAuth
// (the document-wide default unless an operation says `security: []`) and refuses
// Members unless the operation says `x-access: any-session`, so a new operation is
// admin-only unless it opts out.
func requireSession(spec *openapi3.T, authenticate authenticateFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			op := routeFrom(r.Context()).route.Operation
			security := spec.Security
			if op.Security != nil {
				security = *op.Security
			}
			if !slices.ContainsFunc(security, func(req openapi3.SecurityRequirement) bool { _, ok := req["cookieAuth"]; return ok }) {
				next.ServeHTTP(w, r)
				return
			}
			var token string
			if c, err := r.Cookie(sessionCookie); err == nil {
				token = c.Value
			}
			u, err := authenticate(r.Context(), token)
			if err != nil {
				writeError(w, r, err)
				return
			}
			if op.Extensions["x-access"] != "any-session" && u.Role != auth.RoleAdmin {
				writeError(w, r, &httpError{http.StatusForbidden, "forbidden", "only an Admin can do this"})
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
		})
	}
}

func currentUser(ctx context.Context) auth.User {
	u, _ := ctx.Value(userKey{}).(auth.User)
	return u
}

var (
	validateOpts       = &openapi3filter.Options{MultiError: true, AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}
	validateUploadOpts = &openapi3filter.Options{MultiError: true, AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, ExcludeRequestBody: true}
)

// validate checks the request against its OpenAPI operation. Security is already
// checked by requireSession, so the validator's own check is a no-op.
// An upload body is streamed to disk by its handler, so the validator gets the request
// without it: its security check would read any body into memory, even when excluded.
func validate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := routeFrom(r.Context())
		req, opts := r, validateOpts
		if isUpload(m.route.Operation) {
			req, opts = r.WithContext(r.Context()), validateUploadOpts
			req.Body = http.NoBody
		}
		in := &openapi3filter.RequestValidationInput{Request: req, PathParams: m.params, Route: m.route, Options: opts}
		if err := openapi3filter.ValidateRequest(r.Context(), in); err != nil {
			writeError(w, r, requestError(err))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// limitBody caps the request body at maxJSONBody, at the operation's `x-max-body-bytes`
// when the spec sets one, or for an `x-upload-body` operation at maxUpload plus room for
// the multipart framing (its handler caps the file itself at maxUpload).
func limitBody(maxUpload int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			op := routeFrom(r.Context()).route.Operation
			limit := int64(maxJSONBody)
			if v, ok := op.Extensions["x-max-body-bytes"].(float64); ok {
				limit = int64(v)
			}
			if isUpload(op) {
				limit = maxUpload + maxJSONBody
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}

func isUpload(op *openapi3.Operation) bool { return op.Extensions["x-upload-body"] == true }

// withRequest puts the request in the handler's context, for responses that need it
// (http.ServeContent reads Range and conditional headers).
func withRequest(f StrictHandlerFunc, _ string) StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
		return f(context.WithValue(ctx, requestKey{}, r), w, r, req)
	}
}
