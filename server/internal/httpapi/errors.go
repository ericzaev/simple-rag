package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/google/uuid"

	"rag-assistant/server/internal/apikey"
	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/chat"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

// httpError is a protocol-level failure (bad JSON, unknown route) with a fixed status and code.
type httpError struct {
	status  int
	code    string
	message string
}

func (e *httpError) Error() string { return e.message }

// fieldErrors is a 422: every invalid field at once.
type fieldErrors []FieldError

func (e fieldErrors) Error() string { return fmt.Sprintf("%d invalid fields", len(e)) }

// errUnsupportedBody answers a body that is neither of an operation's content types.
var errUnsupportedBody = errors.New("send the body as application/json or multipart/form-data")

func badRequest(err error) error {
	return &httpError{http.StatusBadRequest, "bad_request", strings.SplitN(err.Error(), "\n", 2)[0]}
}

func routeError(err error) error {
	if errors.Is(err, routers.ErrMethodNotAllowed) {
		return &httpError{http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"}
	}
	return &httpError{http.StatusNotFound, "not_found", "not found"}
}

// requestError turns a kin-openapi validation failure into a 422 listing every
// schema error, or a 400 when the request couldn't be read at all.
func requestError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return payloadTooLarge(tooLarge)
	}
	var out fieldErrors
	ok := true
	var walk func(error, string)
	walk = func(err error, field string) {
		switch e := err.(type) {
		case openapi3.MultiError:
			for _, x := range e {
				walk(x, field)
			}
		case *openapi3filter.RequestError:
			if e.Parameter != nil {
				field = e.Parameter.Name
			}
			if e.Err == nil {
				ok = false
				return
			}
			walk(e.Err, field)
		case *openapi3.SchemaError:
			out = append(out, schemaFieldError(e, field))
		default:
			ok = false
		}
	}
	walk(err, "")
	if !ok || len(out) == 0 {
		return badRequest(err)
	}
	return out
}

func payloadTooLarge(e *http.MaxBytesError) *httpError {
	return &httpError{http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("over the limit of %d bytes", e.Limit)}
}

func schemaFieldError(e *openapi3.SchemaError, field string) FieldError {
	path := e.JSONPointer()
	code := map[string]string{
		"required":   "required",
		"properties": "unknown_field",
		"type":       "invalid_type",
		"nullable":   "invalid_type",
		"enum":       "invalid_option",
		"pattern":    "invalid_format",
		"format":     "invalid_format",
		"minLength":  "too_short",
		"maxLength":  "too_long",
		"minItems":   "too_short",
		"maxItems":   "too_long",
		"minimum":    "out_of_range",
		"maximum":    "out_of_range",
	}[e.SchemaField]
	if code == "" {
		code = "invalid"
	}
	if code == "unknown_field" {
		// kin-openapi reports an unknown property on its parent object; name the property itself.
		var key string
		if _, err := fmt.Sscanf(e.Reason, "property %q is unsupported", &key); err == nil {
			path = append(path, key)
		}
	}
	if len(path) > 0 {
		field = strings.Join(path, ".")
	}
	return FieldError{Field: field, Code: code, Message: e.Reason}
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, body := errorResponse(r.Context(), err)
	writeJSON(w, status, body)
}

// errorResponse is the one place that maps an error to a status code and body:
// ValidationErrors for a 422, Error for everything else.
func errorResponse(ctx context.Context, err error) (int, any) {
	rid := requestID(ctx)
	var (
		he         *httpError
		fes        fieldErrors
		taken      auth.ErrEmailTaken
		existingID *uuid.UUID
		pve        provider.ValidationError
		nameTaken  provider.ErrNameTaken
		inUse      provider.ErrInUse
		usedBy     *[]ModelUsage
		kve        knowledge.ValidationError
		kbTaken    knowledge.ErrNameTaken
		embedErr   knowledge.ErrEmbedding
		upstream   *provider.UpstreamError
		ave        apps.ValidationError
		appTaken   apps.ErrNameTaken
		dup        knowledge.ErrDuplicate
		extTaken   knowledge.ErrExternalIDTaken
		bigAudio   provider.FileTooLargeError
		badAudio   chat.AudioError
		notInKB    knowledge.ErrNotInKnowledgeBase
		catUse     knowledge.ErrUsedByCategories
		tooLarge   *http.MaxBytesError
	)
	switch {
	case errors.As(err, &fes):
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: fes}
	case errors.As(err, &pve):
		out := make(fieldErrors, len(pve.Fields))
		for i, f := range pve.Fields {
			out[i] = FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
		}
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: out}
	case errors.As(err, &kve):
		out := make(fieldErrors, len(kve.Fields))
		for i, f := range kve.Fields {
			out[i] = FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
		}
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: out}
	case errors.As(err, &ave):
		out := make(fieldErrors, len(ave.Fields))
		for i, f := range ave.Fields {
			out[i] = FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
		}
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: out}
	case errors.As(err, &notInKB):
		out := make(fieldErrors, len(notInKB.Indexes))
		for i, n := range notInKB.Indexes {
			out[i] = FieldError{Field: fmt.Sprintf("document_ids.%d", n), Code: "not_found", Message: "not a Document of this Knowledge Base"}
		}
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: out}
	case errors.As(err, &badAudio):
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: fieldErrors{{Field: "file", Code: badAudio.Code, Message: badAudio.Message}}}
	case errors.Is(err, chat.ErrBadCursor):
		return http.StatusUnprocessableEntity, ValidationErrors{Errors: fieldErrors{{Field: "cursor", Code: "invalid_format", Message: err.Error()}}}
	case errors.As(err, &he):
	case errors.As(err, &tooLarge):
		he = payloadTooLarge(tooLarge)
	case errors.Is(err, auth.ErrUnauthenticated):
		he = &httpError{http.StatusUnauthorized, "unauthenticated", "log in first"}
	case errors.Is(err, auth.ErrInvalidCredentials):
		he = &httpError{http.StatusUnauthorized, "invalid_credentials", err.Error()}
	case errors.Is(err, auth.ErrAlreadySetUp):
		he = &httpError{http.StatusConflict, "already_set_up", err.Error()}
	case errors.Is(err, auth.ErrNotFound):
		he = &httpError{http.StatusNotFound, "not_found", err.Error()}
	case errors.Is(err, auth.ErrLastAdmin):
		he = &httpError{http.StatusConflict, "last_admin", err.Error()}
	case errors.Is(err, auth.ErrNotInvited):
		he = &httpError{http.StatusConflict, "not_invited", err.Error()}
	case errors.Is(err, auth.ErrInviteInvalid):
		he = &httpError{http.StatusNotFound, "invite_invalid", err.Error()}
	case errors.Is(err, auth.ErrInviteUsed):
		he = &httpError{http.StatusConflict, "invite_used", err.Error()}
	case errors.Is(err, auth.ErrInviteExpired):
		he = &httpError{http.StatusGone, "invite_expired", err.Error()}
	case errors.As(err, &taken):
		he, existingID = &httpError{http.StatusConflict, "email_taken", err.Error()}, &taken.ExistingID
	case errors.Is(err, provider.ErrNotFound):
		he = &httpError{http.StatusNotFound, "not_found", err.Error()}
	case errors.As(err, &nameTaken):
		he = &httpError{http.StatusConflict, "name_taken", err.Error()}
		if nameTaken.ExistingID != uuid.Nil {
			existingID = &nameTaken.ExistingID
		}
	case errors.Is(err, knowledge.ErrNotFound):
		he = &httpError{http.StatusNotFound, "not_found", err.Error()}
	case errors.Is(err, knowledge.ErrNotIndexed):
		he = &httpError{http.StatusConflict, "not_indexed", err.Error()}
	case errors.Is(err, knowledge.ErrReindexing):
		he = &httpError{http.StatusConflict, "reindex_in_progress", err.Error()}
	case errors.As(err, &kbTaken):
		he = &httpError{http.StatusConflict, "name_taken", err.Error()}
		if kbTaken.ExistingID != uuid.Nil {
			existingID = &kbTaken.ExistingID
		}
	case errors.As(err, &dup):
		he = &httpError{http.StatusConflict, "duplicate", err.Error()}
		if dup.ExistingID != uuid.Nil {
			existingID = &dup.ExistingID
		}
	case errors.As(err, &extTaken):
		he = &httpError{http.StatusConflict, "external_id_taken", err.Error()}
		if extTaken.ExistingID != uuid.Nil {
			existingID = &extTaken.ExistingID
		}
	case errors.Is(err, apikey.ErrInvalid):
		he = &httpError{http.StatusUnauthorized, "unauthenticated", "send a valid API Key as Authorization: Bearer <secret>"}
	case errors.Is(err, knowledge.ErrVersionConflict):
		he = &httpError{http.StatusConflict, "version_conflict", err.Error()}
	case errors.Is(err, apikey.ErrWrongScope), errors.Is(err, chat.ErrBadImageLink):
		he = &httpError{http.StatusForbidden, "forbidden", err.Error()}
	case errors.Is(err, errUnsupportedBody):
		he = &httpError{http.StatusBadRequest, "bad_request", err.Error()}
	case errors.Is(err, apikey.ErrNotFound):
		he = &httpError{http.StatusNotFound, "not_found", err.Error()}
	case errors.As(err, &bigAudio):
		he = &httpError{http.StatusRequestEntityTooLarge, "audio_too_large", err.Error()}
	case errors.Is(err, chat.ErrVoiceDisabled):
		he = &httpError{http.StatusConflict, "voice_input_disabled", err.Error()}
	case errors.Is(err, apps.ErrNotFound), errors.Is(err, chat.ErrNotFound):
		he = &httpError{http.StatusNotFound, "not_found", err.Error()}
	case errors.As(err, &appTaken):
		he = &httpError{http.StatusConflict, "name_taken", err.Error()}
		if appTaken.ExistingID != uuid.Nil {
			existingID = &appTaken.ExistingID
		}
	case errors.As(err, &upstream) && upstream.Status == 0:
		// No answer, or an unreadable one: the details can name the provider's internal host,
		// so they go to the log only (Admins see them in Test connection and Document reasons).
		logger(ctx).Warn("the model provider failed", "err", err)
		msg := "the Model provider could not be reached"
		if upstream.Unreadable {
			msg = "the Model provider sent an unreadable reply"
		}
		he = &httpError{http.StatusBadGateway, "upstream_error", msg}
	case errors.As(err, &upstream), errors.Is(err, provider.ErrStreamCut), errors.Is(err, chat.ErrTranscribeTimeout):
		he = &httpError{http.StatusBadGateway, "upstream_error", err.Error()}
	case errors.Is(err, chat.ErrPrompt): // chat logged the details with the App id
		he = &httpError{http.StatusInternalServerError, "prompt_error", err.Error()}
	case errors.Is(err, knowledge.ErrUploadInterrupted):
		// The client left mid-upload or cut its body short; nobody reads this either.
		he = &httpError{http.StatusBadRequest, "bad_request", knowledge.ErrUploadInterrupted.Error()}
	case errors.Is(err, context.Canceled):
		// The client left; nobody reads this, and it is no server fault worth an error log.
		he = &httpError{499, "canceled", "the request was cancelled"}
	case errors.As(err, &embedErr):
		he = &httpError{http.StatusBadGateway, "upstream_error", err.Error()}
	case errors.As(err, &catUse):
		u := []ModelUsage{}
		for _, c := range catUse.UsedBy {
			u = append(u, ModelUsage{Kind: "category", Id: c.AppID, Name: c.AppName + " / " + c.Category})
		}
		he, usedBy = &httpError{http.StatusConflict, "in_use", catUse.Message}, &u
	case errors.As(err, &inUse):
		u, msg := toUsages(inUse.UsedBy), inUse.Message
		if msg == "" {
			msg = "in use; remove it from everything listed in used_by first"
		}
		he, usedBy = &httpError{http.StatusConflict, "in_use", msg}, &u
	default:
		logger(ctx).Error("request failed", "err", err)
		he = &httpError{http.StatusInternalServerError, "internal", "internal error; quote the request id when reporting it"}
	}
	var body Error
	body.Error.Code, body.Error.Message, body.Error.RequestId, body.Error.ExistingId, body.Error.UsedBy = he.code, he.message, rid, existingID, usedBy
	return he.status, body
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
