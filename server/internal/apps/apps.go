// Package apps owns Apps: the prompt, the chat Model and its settings, and the Knowledge
// Bases an App answers from.
package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/knowledge"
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
	// Categories route each question to some of the App's Knowledge Bases; none searches them all.
	Categories []Category
	// ClassificationModelID classifies questions; nil when the chat Model does.
	ClassificationModelID *uuid.UUID
	// NoCategoryReply answers a question that fits no Category; nil searches all Knowledge Bases.
	NoCategoryReply *string
	// SuggestedQuestions: answers end with Suggested Questions the Classification Model writes.
	SuggestedQuestions bool
}

// Category is a named topic of an App: its questions search only its Knowledge Bases, which
// are some of the App's, and only their Documents matching its static Metadata filter.
type Category struct {
	Name             string                `json:"name"`
	Description      string                `json:"description"`
	KnowledgeBaseIDs []uuid.UUID           `json:"knowledge_base_ids"`
	Filter           []knowledge.Condition `json:"filter"`
}

// ClassifierID is the chat Model that runs Classification.
func (s Settings) ClassifierID() uuid.UUID {
	if s.ClassificationModelID != nil {
		return *s.ClassificationModelID
	}
	return s.ChatModelID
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
	knowledge *knowledge.Service // Metadata Field schemas, which Category filters are checked against
}

func New(pool *pgxpool.Pool, providers *provider.Service, kn *knowledge.Service) *Service {
	return &Service{pool: pool, q: db.New(pool), providers: providers, knowledge: kn}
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
		if out[i], err = toApp(r.App, r.KnowledgeBaseIds, r.Categories); err != nil {
			return nil, err
		}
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
	return toApp(r.App, r.KnowledgeBaseIds, r.Categories)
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
			ClassificationModelID: in.ClassificationModelID, NoCategoryReply: in.NoCategoryReply, SuggestedQuestions: in.SuggestedQuestions,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return s.nameTaken(ctx, in.Name)
		}
		if err != nil {
			return s.writeError("creating app", err)
		}
		return s.setKnowledgeBasesAndCategories(ctx, tx, id, in)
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
			ClassificationModelID: in.ClassificationModelID, NoCategoryReply: in.NoCategoryReply, SuggestedQuestions: in.SuggestedQuestions,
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
		return s.setKnowledgeBasesAndCategories(ctx, tx, id, in)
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

// setKnowledgeBasesAndCategories replaces the App's Knowledge Bases, then its Categories.
// Static filters were checked by validate; they are checked again here, against the schemas read
// under a lock that keeps them from changing (a field deleted meanwhile) until the commit.
func (s *Service) setKnowledgeBasesAndCategories(ctx context.Context, tx pgx.Tx, appID uuid.UUID, in Settings) error {
	q := s.q.WithTx(tx)
	var filtered []uuid.UUID // the Knowledge Bases of Categories with a filter
	for _, c := range in.Categories {
		if len(c.Filter) > 0 {
			filtered = append(filtered, c.KnowledgeBaseIDs...)
		}
	}
	if len(filtered) > 0 {
		schema, err := s.knowledge.LockedFields(ctx, tx, filtered)
		if err != nil {
			return err
		}
		var fields []FieldError
		for i, c := range in.Categories {
			_, errs := knowledge.CheckFilter(knowledge.FieldsIn(schema, c.KnowledgeBaseIDs), c.Filter)
			for _, e := range errs {
				fields = append(fields, FieldError{fmt.Sprintf("categories.%d.filter.%s", i, e.Field), e.Code, e.Message})
			}
		}
		if len(fields) > 0 {
			return ValidationError{fields}
		}
	}
	if err := q.SetAppKnowledgeBases(ctx, db.SetAppKnowledgeBasesParams{AppID: appID, Ids: in.KnowledgeBaseIDs}); err != nil {
		return s.writeError("attaching knowledge bases", err)
	}
	if err := q.DeleteAppCategories(ctx, appID); err != nil {
		return fmt.Errorf("removing categories: %w", err)
	}
	for i, c := range in.Categories {
		filter, err := json.Marshal(c.Filter)
		if err != nil {
			return fmt.Errorf("encoding the filter of category %d: %w", i, err)
		}
		err = q.CreateCategory(ctx, db.CreateCategoryParams{AppID: appID, Position: int32(i), Name: c.Name, Description: c.Description, KbIds: c.KnowledgeBaseIDs, Filter: filter})
		if err != nil {
			return s.writeError("creating categories", err)
		}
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
		case strings.Contains(pg.ConstraintName, "classification_model"):
			field = "classification_model_id"
		case strings.HasPrefix(pg.ConstraintName, "category_"):
			field = "categories"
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
	if msg := CheckPrompt(in.SystemPrompt); msg != "" {
		fields = append(fields, FieldError{"system_prompt", "invalid_template", msg})
	}
	if strings.TrimSpace(in.NotFoundReply) == "" {
		fields = append(fields, FieldError{"not_found_reply", "required", "not_found_reply must not be blank"})
	}
	if in.NoCategoryReply != nil && strings.TrimSpace(*in.NoCategoryReply) == "" {
		fields = append(fields, FieldError{"no_category_reply", "required", "no_category_reply must not be blank; leave it out to search all Knowledge Bases"})
	}
	for _, m := range []struct {
		field string
		id    *uuid.UUID
		want  provider.ModelType
	}{
		{"chat_model_id", &in.ChatModelID, provider.TypeChat},
		{"speech_to_text_model_id", in.SpeechToTextModelID, provider.TypeSpeechToText},
		{"classification_model_id", in.ClassificationModelID, provider.TypeChat},
	} {
		if m.id == nil {
			continue
		}
		got, err := s.providers.Model(ctx, *m.id)
		switch {
		case errors.Is(err, provider.ErrNotFound):
			fields = append(fields, FieldError{m.field, "invalid_option", "no Model has this id"})
		case err != nil:
			return err
		case got.Type != m.want:
			fields = append(fields, FieldError{m.field, "not_applicable", fmt.Sprintf("%s is a %s Model; pick a %s Model", got.Name, got.Type, m.want)})
		}
	}
	schema, err := s.knowledge.FieldsOf(ctx, in.KnowledgeBaseIDs) // every Category's filter is checked against its Knowledge Bases' part
	if err != nil {
		return fmt.Errorf("loading metadata fields: %w", err)
	}
	names := map[string]bool{}
	for i := range in.Categories {
		c := &in.Categories[i]
		c.Name, c.Description = strings.TrimSpace(c.Name), strings.TrimSpace(c.Description)
		switch key := strings.ToLower(c.Name); {
		case c.Name == "":
			fields = append(fields, FieldError{fmt.Sprintf("categories.%d.name", i), "required", "name must not be blank"})
		case strings.ContainsFunc(c.Name, unicode.IsControl): // it goes into the Classification prompt as one line
			fields = append(fields, FieldError{fmt.Sprintf("categories.%d.name", i), "invalid_format", "name must be one line, without tabs"})
		case names[key]:
			fields = append(fields, FieldError{fmt.Sprintf("categories.%d.name", i), "taken", "another Category of this App has this name"})
		default:
			names[key] = true
		}
		if c.Description == "" {
			fields = append(fields, FieldError{fmt.Sprintf("categories.%d.description", i), "required", "description must not be blank: Classification reads it"})
		}
		attached := true
		for j, id := range c.KnowledgeBaseIDs {
			if !slices.Contains(in.KnowledgeBaseIDs, id) {
				attached = false
				fields = append(fields, FieldError{fmt.Sprintf("categories.%d.knowledge_base_ids.%d", i, j), "not_attached", "a Category can only use the App's own Knowledge Bases"})
			}
		}
		if !attached {
			continue // its filter would be checked against the wrong fields
		}
		var errs []knowledge.FieldError
		c.Filter, errs = knowledge.CheckFilter(knowledge.FieldsIn(schema, c.KnowledgeBaseIDs), c.Filter)
		for _, e := range errs {
			fields = append(fields, FieldError{fmt.Sprintf("categories.%d.filter.%s", i, e.Field), e.Code, e.Message})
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

func toApp(r db.App, kbIDs []uuid.UUID, categories []byte) (App, error) {
	a := App{
		ID: r.ID,
		Settings: Settings{
			Name: r.Name, Description: r.Description, SystemPrompt: r.SystemPrompt, ChatModelID: r.ChatModelID,
			Temperature: r.Temperature, MaxTokens: int(r.MaxTokens), HistoryWindow: int(r.HistoryWindow),
			TopK: int(r.TopK), NotFoundReply: r.NotFoundReply, KnowledgeBaseIDs: kbIDs, SpeechToTextModelID: r.SpeechToTextModelID,
			ClassificationModelID: r.ClassificationModelID, NoCategoryReply: r.NoCategoryReply, SuggestedQuestions: r.SuggestedQuestions,
		},
		Published: r.Published, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if err := json.Unmarshal(categories, &a.Categories); err != nil {
		return App{}, fmt.Errorf("decoding the categories of app %s: %w", r.ID, err)
	}
	return a, nil
}
