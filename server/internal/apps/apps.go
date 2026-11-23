// Package apps owns Apps: the prompt, the chat Model and its settings, and the Knowledge
// Bases an App answers from.
package apps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/provider"
)

type App struct {
	ID uuid.UUID
	Settings
	Published bool // Members can see it and chat with it
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Settings are what an Admin sets on an App.
type Settings struct {
	Name             string
	Description      string
	SystemPrompt     string
	ChatModelID      uuid.UUID
	Temperature      float32
	MaxTokens        int
	HistoryWindow    int // earlier Messages sent to the chat Model
	TopK             int // most Chunks in the context
	NotFoundReply    string
	KnowledgeBaseIDs []uuid.UUID
	// SpeechToTextModelID turns recorded questions into text; nil when voice input is off.
	SpeechToTextModelID *uuid.UUID
}

var ErrNotFound = errors.New("not found")

// ErrNameTaken means another App has the name. ExistingID is uuid.Nil when the
// conflicting row vanished before it could be looked up.
type ErrNameTaken struct{ ExistingID uuid.UUID }

func (e ErrNameTaken) Error() string { return "an App with this name already exists" }

type FieldError struct{ Field, Code, Message string }

// ValidationError lists every invalid field at once.
type ValidationError struct{ Fields []FieldError }

func (e ValidationError) Error() string { return fmt.Sprintf("%d invalid fields", len(e.Fields)) }

type Service struct {
	pool      *pgxpool.Pool
	q         *db.Queries
	providers *provider.Service
}

func New(pool *pgxpool.Pool, providers *provider.Service) *Service {
	return &Service{pool: pool, q: db.New(pool), providers: providers}
}

// List returns every App.
func (s *Service) List(ctx context.Context) ([]App, error) { return s.list(ctx, false) }

// ListVisible returns the Apps u can chat with: Members see only Published Apps, Admins all.
func (s *Service) ListVisible(ctx context.Context, u auth.User) ([]App, error) {
	return s.list(ctx, publishedOnly(u))
}

// GetVisible is Get for an App u can chat with; any other App is ErrNotFound.
func (s *Service) GetVisible(ctx context.Context, u auth.User, id uuid.UUID) (App, error) {
	a, err := s.Get(ctx, id)
	if err == nil && !a.Published && publishedOnly(u) {
		return App{}, ErrNotFound
	}
	return a, err
}

// VisibleKnowledgeBaseIDs returns the Knowledge Bases whose content u may see through
// Apps: all of them for an Admin (all is true, ids nil), for a Member those attached to a
// Published App (possibly none).
func (s *Service) VisibleKnowledgeBaseIDs(ctx context.Context, u auth.User) (ids []uuid.UUID, all bool, err error) {
	if !publishedOnly(u) {
		return nil, true, nil
	}
	visible, err := s.list(ctx, true)
	if err != nil {
		return nil, false, err
	}
	ids = []uuid.UUID{}
	for _, a := range visible {
		ids = append(ids, a.KnowledgeBaseIDs...)
	}
	return ids, false, nil
}

// publishedOnly is the one visibility rule: Members only see Published Apps.
func publishedOnly(u auth.User) bool { return u.Role != auth.RoleAdmin }

func (s *Service) list(ctx context.Context, publishedOnly bool) ([]App, error) {
	rows, err := s.q.ListApps(ctx, publishedOnly)
	if err != nil {
		return nil, fmt.Errorf("listing apps: %w", err)
	}
	out := make([]App, len(rows))
	for i, r := range rows {
		out[i] = toApp(r.App, r.KnowledgeBaseIds)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (App, error) {
	r, err := s.q.GetApp(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return App{}, ErrNotFound
	}
	if err != nil {
		return App{}, fmt.Errorf("loading app: %w", err)
	}
	return toApp(r.App, r.KnowledgeBaseIds), nil
}

func (s *Service) Create(ctx context.Context, in Settings) (App, error) {
	if err := s.validate(ctx, &in); err != nil {
		return App{}, err
	}
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var err error
		id, err = q.CreateApp(ctx, db.CreateAppParams{
			Name: in.Name, Description: in.Description, SystemPrompt: in.SystemPrompt, ChatModelID: in.ChatModelID,
			Temperature: in.Temperature, MaxTokens: int32(in.MaxTokens), HistoryWindow: int32(in.HistoryWindow),
			TopK: int32(in.TopK), NotFoundReply: in.NotFoundReply, SpeechToTextModelID: in.SpeechToTextModelID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return s.nameTaken(ctx, in.Name)
		}
		if err != nil {
			return s.writeError("creating app", err)
		}
		return s.setKnowledgeBases(ctx, q, id, in.KnowledgeBaseIDs)
	})
	if err != nil {
		return App{}, err
	}
	return s.Get(ctx, id)
}

// Update replaces the settings, including the set of Knowledge Bases.
func (s *Service) Update(ctx context.Context, id uuid.UUID, in Settings) (App, error) {
	if err := s.validate(ctx, &in); err != nil {
		return App{}, err
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.UpdateApp(ctx, db.UpdateAppParams{
			ID: id, Name: in.Name, Description: in.Description, SystemPrompt: in.SystemPrompt, ChatModelID: in.ChatModelID,
			Temperature: in.Temperature, MaxTokens: int32(in.MaxTokens), HistoryWindow: int32(in.HistoryWindow),
			TopK: int32(in.TopK), NotFoundReply: in.NotFoundReply, SpeechToTextModelID: in.SpeechToTextModelID,
		})
		if isViolation(err, "23505") {
			return s.nameTaken(ctx, in.Name)
		}
		if err != nil {
			return s.writeError("updating app", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return s.setKnowledgeBases(ctx, q, id, in.KnowledgeBaseIDs)
	})
	if err != nil {
		return App{}, err
	}
	return s.Get(ctx, id)
}

func (s *Service) SetPublished(ctx context.Context, id uuid.UUID, published bool) (App, error) {
	n, err := s.q.SetAppPublished(ctx, db.SetAppPublishedParams{ID: id, Published: published})
	if err != nil {
		return App{}, fmt.Errorf("publishing app: %w", err)
	}
	if n == 0 {
		return App{}, ErrNotFound
	}
	return s.Get(ctx, id)
}

func (s *Service) setKnowledgeBases(ctx context.Context, q *db.Queries, appID uuid.UUID, kbIDs []uuid.UUID) error {
	if err := q.SetAppKnowledgeBases(ctx, db.SetAppKnowledgeBasesParams{AppID: appID, Ids: kbIDs}); err != nil {
		return s.writeError("attaching knowledge bases", err)
	}
	return nil
}

// writeError turns a foreign key violation, a Model or Knowledge Base deleted since
// validate looked, into a 422.
func (s *Service) writeError(doing string, err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		field := "knowledge_base_ids"
		switch {
		case strings.Contains(pg.ConstraintName, "chat_model"):
			field = "chat_model_id"
		case strings.Contains(pg.ConstraintName, "speech_to_text_model"):
			field = "speech_to_text_model_id"
		}
		return ValidationError{[]FieldError{{field, "invalid_option", "it was deleted meanwhile"}}}
	}
	return fmt.Errorf("%s: %w", doing, err)
}

// validate trims the settings and checks what the OpenAPI schema cannot.
func (s *Service) validate(ctx context.Context, in *Settings) error {
	var fields []FieldError
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Name == "" {
		fields = append(fields, FieldError{"name", "required", "name must not be blank"})
	}
	if strings.TrimSpace(in.NotFoundReply) == "" {
		fields = append(fields, FieldError{"not_found_reply", "required", "not_found_reply must not be blank"})
	}
	m, _, err := s.providers.Resolve(ctx, in.ChatModelID)
	switch {
	case errors.Is(err, provider.ErrNotFound):
		fields = append(fields, FieldError{"chat_model_id", "invalid_option", "no Model has this id"})
	case err != nil:
		return err
	case m.Type != provider.TypeChat:
		fields = append(fields, FieldError{"chat_model_id", "not_applicable", fmt.Sprintf("%s is a %s Model; pick a chat Model", m.Name, m.Type)})
	}
	if in.SpeechToTextModelID != nil {
		m, err := s.providers.Model(ctx, *in.SpeechToTextModelID)
		switch {
		case errors.Is(err, provider.ErrNotFound):
			fields = append(fields, FieldError{"speech_to_text_model_id", "invalid_option", "no Model has this id"})
		case err != nil:
			return err
		case m.Type != provider.TypeSpeechToText:
			fields = append(fields, FieldError{"speech_to_text_model_id", "not_applicable", fmt.Sprintf("%s is a %s Model; pick a speech-to-text Model", m.Name, m.Type)})
		}
	}
	existing, err := s.q.ListExistingKnowledgeBaseIDs(ctx, in.KnowledgeBaseIDs)
	if err != nil {
		return fmt.Errorf("checking knowledge bases: %w", err)
	}
	for i, id := range in.KnowledgeBaseIDs {
		if !slices.Contains(existing, id) {
			fields = append(fields, FieldError{fmt.Sprintf("knowledge_base_ids.%d", i), "invalid_option", "no Knowledge Base has this id"})
		}
	}
	if len(fields) > 0 {
		return ValidationError{fields}
	}
	return nil
}

func (s *Service) nameTaken(ctx context.Context, name string) error {
	id, err := s.q.GetAppByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNameTaken{}
	}
	if err != nil {
		return fmt.Errorf("loading app by name: %w", err)
	}
	return ErrNameTaken{id}
}

func isViolation(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}

func toApp(r db.App, kbIDs []uuid.UUID) App {
	return App{
		ID: r.ID,
		Settings: Settings{
			Name: r.Name, Description: r.Description, SystemPrompt: r.SystemPrompt, ChatModelID: r.ChatModelID,
			Temperature: r.Temperature, MaxTokens: int(r.MaxTokens), HistoryWindow: int(r.HistoryWindow),
			TopK: int(r.TopK), NotFoundReply: r.NotFoundReply, KnowledgeBaseIDs: kbIDs, SpeechToTextModelID: r.SpeechToTextModelID,
		},
		Published: r.Published, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
