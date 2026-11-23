// Package provider owns Model Providers and their Models, keeps provider API keys
// encrypted under the master key, and holds the one OpenAI-compatible client
// (streaming chat, JSON chat, embeddings, Transcripts of audio) the rest of the server uses.
package provider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/db"
)

// DefaultMaxFileSize is a speech-to-text Model's file limit unless the Admin sets one.
const DefaultMaxFileSize = 25 << 20

// ConnectionTimeout bounds a connection test.
const ConnectionTimeout = 10 * time.Second

type ModelType string

const (
	TypeChat         ModelType = "chat"
	TypeEmbedding    ModelType = "embedding"
	TypeSpeechToText ModelType = "speech-to-text"
)

type Provider struct {
	ID         uuid.UUID
	Name       string
	BaseURL    string
	APIKeyMask *string // nil when no key is set
	ModelCount int
	CreatedAt  time.Time
}

// ProviderInput is a provider's settings. On update a nil APIKey keeps the stored
// key and "" clears it; on create both mean no key.
type ProviderInput struct {
	Name    string
	BaseURL string
	APIKey  *string
}

type Model struct {
	ID               uuid.UUID
	ProviderID       uuid.UUID
	Name             string
	Type             ModelType
	StructuredOutput bool
	StreamUsage      bool
	MaxInputTokens   *int
	MaxFileSizeBytes *int64
	UsedBy           []Usage
	CreatedAt        time.Time
}

// ModelInput is a Model's settings. Type is ignored on update: it never changes.
type ModelInput struct {
	Name             string
	Type             ModelType
	StructuredOutput bool
	StreamUsage      bool
	MaxInputTokens   *int
	MaxFileSizeBytes *int64
}

// Usage is something that uses a Model, such as a Knowledge Base or an App.
type Usage struct {
	Kind string
	ID   uuid.UUID
	Name string
}

// ConnectionResult is the outcome of a connection test. Status is 0 when the
// provider could not be reached at all.
type ConnectionResult struct {
	OK      bool
	Status  int
	Message string
	Models  []string
}

var ErrNotFound = errors.New("not found")

// ErrNameTaken means another provider, or another Model of the same provider, has the name.
// ExistingID is uuid.Nil when the conflicting row vanished before it could be looked up.
type ErrNameTaken struct{ ExistingID uuid.UUID }

func (e ErrNameTaken) Error() string { return "the name is already taken" }

// ErrInUse refuses a delete, or a rename of a Model Knowledge Bases index with. UsedBy can
// be empty when only the database's foreign key caught it. Message, when set, says why.
type ErrInUse struct {
	UsedBy  []Usage
	Message string
}

func (e ErrInUse) Error() string { return "the Model is in use" }

type FieldError struct{ Field, Code, Message string }

// ValidationError lists every invalid field at once.
type ValidationError struct{ Fields []FieldError }

func (e ValidationError) Error() string { return fmt.Sprintf("%d invalid fields", len(e.Fields)) }

type Service struct {
	pool *pgxpool.Pool
	q    *db.Queries
	keys cipher.AEAD
}

// New takes the 32-byte master key; provider keys are sealed under a sub-key derived from it.
func New(pool *pgxpool.Pool, masterKey []byte) (*Service, error) {
	keys, err := keyCipher(masterKey)
	if err != nil {
		return nil, err
	}
	return &Service{pool: pool, q: db.New(pool), keys: keys}, nil
}

func keyCipher(masterKey []byte) (cipher.AEAD, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("master key must be 32 bytes, got %d", len(masterKey))
	}
	sub, err := hkdf.Key(sha256.New, masterKey, nil, "rag-assistant provider api keys", 32)
	if err != nil {
		return nil, fmt.Errorf("deriving the provider key: %w", err)
	}
	block, err := aes.NewCipher(sub)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block) // the nonce is stored in front of the ciphertext
}

// maskKey shows the first 3 and last 4 characters, or nothing of a key too short to spare them.
func maskKey(key string) string {
	r := []rune(key)
	if len(r) < 16 {
		return "…"
	}
	return string(r[:3]) + "…" + string(r[len(r)-4:])
}

func (s *Service) ListProviders(ctx context.Context) ([]Provider, error) {
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing providers: %w", err)
	}
	out := make([]Provider, len(rows))
	for i, r := range rows {
		out[i] = Provider{r.ID, r.Name, r.BaseUrl, r.ApiKeyMask, int(r.ModelCount), r.CreatedAt}
	}
	return out, nil
}

// requireName trims the name and refuses an empty one.
func requireName(name *string) error {
	*name = strings.TrimSpace(*name)
	if *name == "" {
		return ValidationError{[]FieldError{{"name", "required", "name must not be blank"}}}
	}
	return nil
}

func (s *Service) CreateProvider(ctx context.Context, in ProviderInput) (Provider, error) {
	if err := requireName(&in.Name); err != nil {
		return Provider{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Provider{}, err
	}
	in.BaseURL = strings.TrimRight(in.BaseURL, "/")
	p := db.CreateProviderParams{ID: id, Name: in.Name, BaseUrl: in.BaseURL}
	if in.APIKey != nil && *in.APIKey != "" {
		p.ApiKey, p.ApiKeyMask = s.seal(id, *in.APIKey)
	}
	row, err := s.q.CreateProvider(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, s.providerNameTaken(ctx, in.Name)
	}
	if err != nil {
		return Provider{}, fmt.Errorf("creating provider: %w", err)
	}
	return toProvider(row, 0), nil
}

func (s *Service) UpdateProvider(ctx context.Context, id uuid.UUID, in ProviderInput) (Provider, error) {
	if err := requireName(&in.Name); err != nil {
		return Provider{}, err
	}
	cur, err := s.q.GetProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, fmt.Errorf("loading provider: %w", err)
	}
	in.BaseURL = strings.TrimRight(in.BaseURL, "/")
	if in.APIKey == nil && cur.ApiKey != nil && in.BaseURL != cur.BaseUrl {
		return Provider{}, ValidationError{[]FieldError{{"api_key", "required", "re-enter the API key, or send an empty one to clear it, when changing the base URL"}}}
	}
	p := db.UpdateProviderParams{ID: id, Name: in.Name, BaseUrl: in.BaseURL, SetKey: in.APIKey != nil}
	if in.APIKey != nil && *in.APIKey != "" {
		p.ApiKey, p.ApiKeyMask = s.seal(id, *in.APIKey)
	}
	row, err := s.q.UpdateProvider(ctx, p)
	if isViolation(err, "23505") {
		return Provider{}, s.providerNameTaken(ctx, in.Name)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, fmt.Errorf("updating provider: %w", err)
	}
	n, err := s.q.CountProviderModels(ctx, id)
	if err != nil {
		return Provider{}, fmt.Errorf("counting models: %w", err)
	}
	return toProvider(row, int(n)), nil
}

// DeleteProvider deletes the provider with its Models, unless one of them is in use.
func (s *Service) DeleteProvider(ctx context.Context, id uuid.UUID) error {
	ids, err := s.q.ListModelIDs(ctx, id)
	if err != nil {
		return fmt.Errorf("listing models: %w", err)
	}
	return s.deleteUnlessUsed(ctx, ids, func() (int64, error) { return s.q.DeleteProvider(ctx, id) })
}

// TestProvider tests the saved settings with the stored key.
func (s *Service) TestProvider(ctx context.Context, id uuid.UUID) (ConnectionResult, error) {
	p, err := s.q.GetProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectionResult{}, ErrNotFound
	}
	if err != nil {
		return ConnectionResult{}, fmt.Errorf("loading provider: %w", err)
	}
	key, err := s.open(p.ID, p.ApiKey)
	if err != nil {
		return ConnectionResult{}, err
	}
	return TestConnection(ctx, p.BaseUrl, key), nil
}

// TestConnection calls GET {baseURL}/models and reports what happened.
func TestConnection(ctx context.Context, baseURL, apiKey string) ConnectionResult {
	ctx, cancel := context.WithTimeout(ctx, ConnectionTimeout)
	defer cancel()
	models, err := listModels(ctx, Target{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey})
	var up *UpstreamError
	switch {
	case err == nil:
		return ConnectionResult{OK: true, Models: models}
	case errors.As(err, &up):
		return ConnectionResult{Status: up.Status, Message: up.Message}
	case errors.Is(err, context.DeadlineExceeded):
		return ConnectionResult{Message: fmt.Sprintf("timed out after %s", ConnectionTimeout)}
	default:
		return ConnectionResult{Message: err.Error()}
	}
}

func (s *Service) ListModels(ctx context.Context, providerID uuid.UUID) ([]Model, error) {
	if _, err := s.q.GetProvider(ctx, providerID); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("loading provider: %w", err)
	}
	rows, err := s.q.ListModels(ctx, providerID)
	if err != nil {
		return nil, fmt.Errorf("listing models: %w", err)
	}
	return s.withUsages(ctx, rows)
}

// ListAllModels lists the Models of every provider, only those of typ when it is set.
func (s *Service) ListAllModels(ctx context.Context, typ *ModelType) ([]Model, error) {
	rows, err := s.q.ListAllModels(ctx, (*string)(typ))
	if err != nil {
		return nil, fmt.Errorf("listing models: %w", err)
	}
	return s.withUsages(ctx, rows)
}

// Model returns the Model id, without its usages or its provider's key.
func (s *Service) Model(ctx context.Context, id uuid.UUID) (Model, error) {
	r, err := s.q.GetModel(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, ErrNotFound
	}
	if err != nil {
		return Model{}, fmt.Errorf("loading model: %w", err)
	}
	return toModel(r), nil
}

// Resolve returns the Model and the Target that reaches it, with its provider's key decrypted.
func (s *Service) Resolve(ctx context.Context, modelID uuid.UUID) (Model, Target, error) {
	r, err := s.q.GetModelWithProvider(ctx, modelID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, Target{}, ErrNotFound
	}
	if err != nil {
		return Model{}, Target{}, fmt.Errorf("loading model: %w", err)
	}
	key, err := s.open(r.Model.ProviderID, r.ApiKey)
	if err != nil {
		return Model{}, Target{}, err
	}
	m := toModel(r.Model)
	t := Target{BaseURL: r.BaseUrl, APIKey: key, Model: m.Name, StructuredOutput: m.StructuredOutput, StreamUsage: m.StreamUsage}
	if m.MaxFileSizeBytes != nil {
		t.MaxFileSize = *m.MaxFileSizeBytes
	}
	return m, t, nil
}

func (s *Service) withUsages(ctx context.Context, rows []db.Model) ([]Model, error) {
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	usages, err := s.usages(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Model, len(rows))
	for i, r := range rows {
		out[i] = toModel(r)
		for _, u := range usages {
			if u.ModelID == r.ID {
				out[i].UsedBy = append(out[i].UsedBy, Usage{u.Kind, u.ID, u.Name})
			}
		}
	}
	return out, nil
}

func (s *Service) CreateModel(ctx context.Context, providerID uuid.UUID, in ModelInput) (Model, error) {
	if err := validateModel(&in); err != nil {
		return Model{}, err
	}
	row, err := s.q.CreateModel(ctx, db.CreateModelParams{
		ProviderID: providerID, Name: in.Name, Type: string(in.Type),
		StructuredOutput: in.StructuredOutput, StreamUsage: in.StreamUsage,
		MaxInputTokens: int32p(in.MaxInputTokens), MaxFileSizeBytes: in.MaxFileSizeBytes,
	})
	if isViolation(err, "23503") {
		return Model{}, ErrNotFound
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, s.modelNameTaken(ctx, providerID, in.Name)
	}
	if err != nil {
		return Model{}, fmt.Errorf("creating model: %w", err)
	}
	return toModel(row), nil
}

func (s *Service) UpdateModel(ctx context.Context, id uuid.UUID, in ModelInput) (Model, error) {
	cur, err := s.q.GetModel(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, ErrNotFound
	}
	if err != nil {
		return Model{}, fmt.Errorf("loading model: %w", err)
	}
	in.Type = ModelType(cur.Type)
	if err := validateModel(&in); err != nil {
		return Model{}, err
	}
	if in.Name != cur.Name && in.Type == TypeEmbedding {
		if err := s.refuseRenameOfIndexed(ctx, id); err != nil {
			return Model{}, err
		}
	}
	row, err := s.q.UpdateModel(ctx, db.UpdateModelParams{
		ID: id, Name: in.Name, StructuredOutput: in.StructuredOutput, StreamUsage: in.StreamUsage,
		MaxInputTokens: int32p(in.MaxInputTokens), MaxFileSizeBytes: in.MaxFileSizeBytes,
	})
	if isViolation(err, "23505") {
		return Model{}, s.modelNameTaken(ctx, cur.ProviderID, in.Name)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, ErrNotFound
	}
	if err != nil {
		return Model{}, fmt.Errorf("updating model: %w", err)
	}
	m := toModel(row)
	if m.UsedBy, err = s.modelUsages(ctx, id); err != nil {
		return Model{}, err
	}
	return m, nil
}

func (s *Service) DeleteModel(ctx context.Context, id uuid.UUID) error {
	return s.deleteUnlessUsed(ctx, []uuid.UUID{id}, func() (int64, error) { return s.q.DeleteModel(ctx, id) })
}

// deleteUnlessUsed refuses when anything uses the Models. The RESTRICT foreign keys are
// the backstop for a user that appears between the check and the delete.
func (s *Service) deleteUnlessUsed(ctx context.Context, modelIDs []uuid.UUID, del func() (int64, error)) error {
	used, err := s.usages(ctx, modelIDs)
	if err != nil {
		return err
	}
	if len(used) > 0 {
		return inUse(used)
	}
	n, err := del()
	if isViolation(err, "23001") || isViolation(err, "23503") { // restrict_violation, foreign_key_violation
		if used, err = s.usages(ctx, modelIDs); err != nil {
			return err
		}
		return inUse(used)
	}
	if err != nil {
		return fmt.Errorf("deleting: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// refuseRenameOfIndexed refuses renaming a Model that Knowledge Bases index with: another
// upstream model would give vectors of another meaning, or size, than those stored.
// Changing the provider's base URL stays allowed: the same model on a new host.
func (s *Service) refuseRenameOfIndexed(ctx context.Context, id uuid.UUID) error {
	used, err := s.modelUsages(ctx, id)
	if err != nil {
		return err
	}
	kbs := slices.DeleteFunc(used, func(u Usage) bool { return u.Kind != "knowledge_base" })
	if len(kbs) == 0 {
		return nil
	}
	return ErrInUse{UsedBy: kbs, Message: "Knowledge Bases are indexed with this Model, so its name cannot change; change their embedding Model instead"}
}

func inUse(rows []db.ListModelUsagesRow) ErrInUse {
	e := ErrInUse{UsedBy: []Usage{}}
	for _, r := range rows {
		e.UsedBy = append(e.UsedBy, Usage{r.Kind, r.ID, r.Name})
	}
	return e
}

func (s *Service) usages(ctx context.Context, modelIDs []uuid.UUID) ([]db.ListModelUsagesRow, error) {
	rows, err := s.q.ListModelUsages(ctx, modelIDs)
	if err != nil {
		return nil, fmt.Errorf("listing model usages: %w", err)
	}
	return rows, nil
}

func (s *Service) modelUsages(ctx context.Context, id uuid.UUID) ([]Usage, error) {
	rows, err := s.usages(ctx, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}
	return inUse(rows).UsedBy, nil
}

// validateModel checks that the capabilities fit the type and fills in defaults.
func validateModel(in *ModelInput) error {
	var fields []FieldError
	if err := requireName(&in.Name); err != nil {
		fields = append(fields, err.(ValidationError).Fields...)
	}
	notFor := func(field, types string) {
		fields = append(fields, FieldError{field, "not_applicable", fmt.Sprintf("%s applies only to %s Models", field, types)})
	}
	if in.Type != TypeChat {
		if in.StructuredOutput {
			notFor("structured_output", "chat")
		}
		if in.StreamUsage {
			notFor("stream_usage", "chat")
		}
	}
	if in.Type != TypeEmbedding && in.MaxInputTokens != nil {
		notFor("max_input_tokens", "embedding")
	}
	if in.Type != TypeSpeechToText && in.MaxFileSizeBytes != nil {
		notFor("max_file_size_bytes", "speech-to-text")
	}
	if len(fields) > 0 {
		return ValidationError{fields}
	}
	if in.Type == TypeSpeechToText && in.MaxFileSizeBytes == nil {
		def := int64(DefaultMaxFileSize)
		in.MaxFileSizeBytes = &def
	}
	return nil
}

// RotateMasterKey re-encrypts every provider key from oldKey to newKey in one
// transaction, so a failure changes nothing. It returns how many keys it re-encrypted.
func RotateMasterKey(ctx context.Context, pool *pgxpool.Pool, oldKey, newKey []byte) (int, error) {
	from, err := keyCipher(oldKey)
	if err != nil {
		return 0, fmt.Errorf("old master key: %w", err)
	}
	to, err := keyCipher(newKey)
	if err != nil {
		return 0, fmt.Errorf("new master key: %w", err)
	}
	var n int
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		// Blocks new providers too, which FOR UPDATE alone would let in under the old key.
		if err := q.LockProvidersForRotation(ctx); err != nil {
			return fmt.Errorf("locking providers: %w", err)
		}
		rows, err := q.ListProviderKeysForUpdate(ctx)
		if err != nil {
			return fmt.Errorf("listing provider keys: %w", err)
		}
		for _, r := range rows {
			plain, err := from.Open(nil, nil, r.ApiKey, r.ID[:])
			if err != nil {
				return fmt.Errorf("provider %s: the old master key does not decrypt its API key", r.ID)
			}
			if err := q.SetProviderKey(ctx, db.SetProviderKeyParams{ID: r.ID, ApiKey: to.Seal(nil, nil, plain, r.ID[:])}); err != nil {
				return fmt.Errorf("storing provider %s key: %w", r.ID, err)
			}
		}
		n = len(rows)
		return nil
	})
	return n, err
}

// seal encrypts a key bound to its provider id, so a ciphertext copied onto another row won't open.
func (s *Service) seal(id uuid.UUID, key string) ([]byte, *string) {
	mask := maskKey(key)
	return s.keys.Seal(nil, nil, []byte(key), id[:]), &mask
}

func (s *Service) open(id uuid.UUID, sealed []byte) (string, error) {
	if sealed == nil {
		return "", nil
	}
	plain, err := s.keys.Open(nil, nil, sealed, id[:])
	if err != nil {
		return "", fmt.Errorf("decrypting the API key of provider %s (wrong MASTER_KEY?): %w", id, err)
	}
	return string(plain), nil
}

func (s *Service) providerNameTaken(ctx context.Context, name string) error {
	p, err := s.q.GetProviderByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNameTaken{}
	}
	if err != nil {
		return fmt.Errorf("loading provider by name: %w", err)
	}
	return ErrNameTaken{p.ID}
}

func (s *Service) modelNameTaken(ctx context.Context, providerID uuid.UUID, name string) error {
	m, err := s.q.GetModelByName(ctx, db.GetModelByNameParams{ProviderID: providerID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNameTaken{}
	}
	if err != nil {
		return fmt.Errorf("loading model by name: %w", err)
	}
	return ErrNameTaken{m.ID}
}

func isViolation(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}

func int32p(v *int) *int32 {
	if v == nil {
		return nil
	}
	n := int32(*v)
	return &n
}

func toProvider(r db.ModelProvider, models int) Provider {
	return Provider{r.ID, r.Name, r.BaseUrl, r.ApiKeyMask, models, r.CreatedAt}
}

func toModel(r db.Model) Model {
	m := Model{
		ID: r.ID, ProviderID: r.ProviderID, Name: r.Name, Type: ModelType(r.Type),
		StructuredOutput: r.StructuredOutput, StreamUsage: r.StreamUsage,
		MaxFileSizeBytes: r.MaxFileSizeBytes, UsedBy: []Usage{}, CreatedAt: r.CreatedAt,
	}
	if r.MaxInputTokens != nil {
		n := int(*r.MaxInputTokens)
		m.MaxInputTokens = &n
	}
	return m
}
