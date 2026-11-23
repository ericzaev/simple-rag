package httpapi

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"
)

type reqInfo struct {
	id     string
	logger *slog.Logger
}

type reqKey struct{}

func requestID(ctx context.Context) string {
	ri, _ := ctx.Value(reqKey{}).(reqInfo)
	return ri.id
}

func logger(ctx context.Context) *slog.Logger {
	if ri, ok := ctx.Value(reqKey{}).(reqInfo); ok {
		return ri.logger
	}
	return slog.Default()
}

// withRequestID gives each request an id (also sent as X-Request-Id) and a logger carrying it.
func withRequestID(base *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := rand.Text()[:16]
			w.Header().Set("X-Request-Id", id)
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reqKey{}, reqInfo{id: id, logger: base.With("request_id", id)})))
		})
	}
}

// accessLog writes one line per request.
func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		logger(r.Context()).Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "duration_ms", time.Since(start).Milliseconds())
	})
}

// recoverPanics turns a panic into a logged 500 with the request id.
func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			logger(r.Context()).Error("panic", "panic", v, "stack", string(debug.Stack()))
			if rec.status == 0 {
				writeError(rec, r, errors.New("panic"))
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach Flush for SSE.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
