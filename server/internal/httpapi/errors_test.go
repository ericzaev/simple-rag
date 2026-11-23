package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"rag-assistant/server/internal/knowledge"
)

func errorFor(err error) (int, Error, string) {
	var logs bytes.Buffer
	ctx := context.WithValue(context.Background(), reqKey{}, reqInfo{id: "r1", logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	status, body := errorResponse(ctx, err)
	e, _ := body.(Error)
	return status, e, logs.String()
}

// A client that leaves mid-upload cuts the body short; that is its doing, not a server error.
func TestErrorResponse_AnUploadCutShortIs400WithoutAnErrorLog(t *testing.T) {
	status, e, logs := errorFor(fmt.Errorf("%w: %w", knowledge.ErrUploadInterrupted, io.ErrUnexpectedEOF))
	if status != http.StatusBadRequest || e.Error.Code != "bad_request" || logs != "" {
		t.Errorf("want 400 bad_request and no log, got %d %+v, logs %q", status, e, logs)
	}
}

// Any other truncated read, say a provider's or the database's, is the server's problem.
func TestErrorResponse_OtherUnexpectedEOFsAreLogged500s(t *testing.T) {
	status, e, logs := errorFor(fmt.Errorf("reading the provider's answer: %w", io.ErrUnexpectedEOF))
	if status != http.StatusInternalServerError || e.Error.Code != "internal" || logs == "" {
		t.Errorf("want a logged 500, got %d %+v, logs %q", status, e, logs)
	}
}

func TestErrorResponse_AnUploadOverTheLimitIs413(t *testing.T) {
	status, e, _ := errorFor(fmt.Errorf("%w: %w", knowledge.ErrUploadInterrupted, &http.MaxBytesError{Limit: 1024}))
	if status != http.StatusRequestEntityTooLarge || e.Error.Code != "payload_too_large" {
		t.Errorf("the size limit wins over the interruption: got %d %+v", status, e)
	}
}
