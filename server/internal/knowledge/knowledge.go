// Package knowledge owns Knowledge Bases, their Documents and Chunks, and indexing:
// a Document change commits together with its River job, and the job splits, embeds
// and writes the vectors.
package knowledge

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // tz names for the Document list, whatever the host has
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"rag-assistant/server/internal/chunk"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/provider"
	"rag-assistant/server/internal/vector"
)

// ProbeTimeout bounds the embedding call that learns a new Knowledge Base's vector size.
const ProbeTimeout = 30 * time.Second

// embedBatch is how many Chunks go into one embeddings request.
const embedBatch = 64

type KnowledgeBase struct {
	ID               uuid.UUID
	EmbeddingModelID uuid.UUID
	VectorSize       int
	Settings
	DocumentCount int
	Warnings      []Warning
	Reindex       *Reindex // the latest change of embedding Model, while it runs or once it failed
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Reindex is a change of embedding Model: running, or failed with Error.
type Reindex struct {
	Status           string     // running or failed
	EmbeddingModelID *uuid.UUID // the Model being switched to; nil once failed
	Done, Total      int        // Chunks embedded with it, of those there were when it started
	Error            *string
}

// Settings are what an Admin can change on a Knowledge Base.
type Settings struct {
	Name           string
	Description    string
	ChunkSize      int // tokens
	ChunkOverlap   int // tokens
	Separator      string
	ScoreThreshold float32
	// SpeechToTextModelID transcribes uploaded audio; nil when the Knowledge Base takes none.
	SpeechToTextModelID *uuid.UUID
}

// Warning flags a setting that works but is probably a mistake.
type Warning struct{ Code, Field, Message string }

type Document struct {
	ID              uuid.UUID
	KnowledgeBaseID uuid.UUID
	Title           string
	Status          string // "disabled" for a ready Document that is not Enabled
	Enabled         bool   // false when an Admin took it out of answers
	Error           *string
	ChunkCount      int
	ContentHash     string // hex sha256 of the uploaded file's bytes, or of the raw text
	FileName        *string
	FileSize        *int64
	ExternalID      *string
	Metadata        map[string]any // by field key, as stored
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type Chunk struct {
	ID         uuid.UUID
	Position   int
	Text       string
	TokenCount int
	TextHash   string // hex
	Enabled    bool   // false when an Admin took it out of answers
}

// Hit is a Chunk retrieval found, with its similarity to the query. The json names are
// how chat stores it in the logs, so keep them.
type Hit struct {
	ChunkID     uuid.UUID `json:"chunk_id"`
	HitDocument           // the best-ranked of Documents
	Text        string    `json:"text"` // with its Image markers
	Score       float32   `json:"score"`
	// ImageIDs are the Images whose markers are in Text, in order. Absent from snapshots
	// stored before Images existed.
	ImageIDs []uuid.UUID `json:"image_ids,omitempty"`
	// Documents are every Document a Chunk with this text was found in, the best-ranked first:
	// such Chunks are collapsed into one Hit. Absent from snapshots stored before collapsing.
	// Only the best-ranked maxDocuments are kept; DocumentsTotal counts them all.
	Documents      []HitDocument `json:"documents,omitempty"`
	DocumentsTotal int           `json:"documents_total,omitempty"`
}

// maxDocuments caps the Documents listed for one collapsed Chunk: boilerplate in hundreds of
// Documents would otherwise fill the chat Model's context and the logs.
const maxDocuments = 5

// AllDocuments are the Documents listed for the Hit, the best-ranked first, and how many it
// was found in; in a snapshot stored before Chunks were collapsed, just its own.
func (h Hit) AllDocuments() (docs []HitDocument, total int) {
	if len(h.Documents) == 0 {
		return []HitDocument{h.HitDocument}, 1
	}
	return h.Documents, max(h.DocumentsTotal, len(h.Documents))
}

// HitDocument is a Document a Hit was found in.
type HitDocument struct {
	DocumentID      uuid.UUID `json:"document_id"`
	KnowledgeBaseID uuid.UUID `json:"knowledge_base_id"`
	DocumentTitle   string    `json:"document_title"`
	// Metadata is the Document's, as shown to people and the chat Model. Absent from snapshots
	// stored before Metadata existed.
	Metadata []MetadataValue `json:"metadata,omitempty"`
}

var ErrNotFound = errors.New("not found")

// ErrNameTaken means another Knowledge Base has the name. ExistingID is uuid.Nil when the
// conflicting row vanished before it could be looked up.
type ErrNameTaken struct{ ExistingID uuid.UUID }

func (e ErrNameTaken) Error() string { return "a Knowledge Base with this name already exists" }

// ErrDuplicate means the Knowledge Base already holds a Document, without External ID, with
// the same content. ExistingID is uuid.Nil when that Document vanished before it could be looked up.
type ErrDuplicate struct{ ExistingID uuid.UUID }

func (e ErrDuplicate) Error() string {
	return "the Knowledge Base already has a Document with this content"
}

// ErrEmbedding means the embedding Model could not be called; Message says why, Err is the cause.
type ErrEmbedding struct {
	Message string
	Err     error
}

func (e ErrEmbedding) Error() string { return e.Message }
func (e ErrEmbedding) Unwrap() error { return e.Err }

type FieldError struct{ Field, Code, Message string }

// ValidationError lists every invalid field at once.
type ValidationError struct{ Fields []FieldError }

func (e ValidationError) Error() string { return fmt.Sprintf("%d invalid fields", len(e.Fields)) }

type Service struct {
	pool      *pgxpool.Pool
	q         *db.Queries
	providers *provider.Service
	vectors   *vector.Client
	queue     *river.Client[pgx.Tx] // insert-only; the jobs package runs the workers
	files     string                // root of the files volume
	limits    extract.Limits        // what extracting one upload may cost
	logger    *slog.Logger
}

// New takes the root of the files volume, where uploaded originals are kept, the limits
// of extracting their text, and the logger for what indexing goes on past (dropped Images).
func New(pool *pgxpool.Pool, providers *provider.Service, vectors *vector.Client, files string, limits extract.Limits, logger *slog.Logger) (*Service, error) {
	queue, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return nil, fmt.Errorf("creating river insert client: %w", err)
	}
	return &Service{pool: pool, q: db.New(pool), providers: providers, vectors: vectors, queue: queue, files: files, limits: limits, logger: logger}, nil
}

// IndexDocumentArgs (re)indexes one Document. Re-running it is safe.
type IndexDocumentArgs struct {
	DocumentID uuid.UUID `json:"document_id"`
}

func (IndexDocumentArgs) Kind() string { return "index_document" }

// MaxAttempts: a failure that may pass (Qdrant or the provider briefly down) is retried
// twice before the Document is marked failed.
func (IndexDocumentArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

// TranscribeDocumentArgs turns an audio Document's original into its Transcript, then
// enqueues its indexing. Re-running it is safe.
type TranscribeDocumentArgs struct {
	DocumentID uuid.UUID `json:"document_id"`
}

func (TranscribeDocumentArgs) Kind() string { return "transcribe_document" }

// MaxAttempts: the provider briefly down is retried twice; a refusal or a timeout is not.
func (TranscribeDocumentArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

// DropVectorsArgs drops a deleted Knowledge Base's collections, alias and files.
type DropVectorsArgs struct {
	KnowledgeBaseID uuid.UUID `json:"knowledge_base_id"`
}

func (DropVectorsArgs) Kind() string { return "drop_knowledge_base_vectors" }

func (s *Service) List(ctx context.Context) ([]KnowledgeBase, error) {
	rows, err := s.q.ListKnowledgeBases(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing knowledge bases: %w", err)
	}
	out := make([]KnowledgeBase, len(rows))
	for i, r := range rows {
		out[i] = toKnowledgeBase(r.KnowledgeBase, r.MaxInputTokens, r.DocumentCount)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (KnowledgeBase, error) {
	r, err := s.q.GetKnowledgeBase(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return KnowledgeBase{}, ErrNotFound
	}
	if err != nil {
		return KnowledgeBase{}, fmt.Errorf("loading knowledge base: %w", err)
	}
	return toKnowledgeBase(r.KnowledgeBase, r.MaxInputTokens, r.DocumentCount), nil
}

// Create learns the vector size by embedding a probe text, creates the collection and
// its alias, then the row. If any step fails nothing is left behind.
func (s *Service) Create(ctx context.Context, modelID uuid.UUID, in Settings) (KnowledgeBase, error) {
	fields, err := s.validate(ctx, &in)
	if err != nil {
		return KnowledgeBase{}, err
	}
	m, target, fe, err := s.embeddingModel(ctx, modelID)
	if err != nil {
		return KnowledgeBase{}, err
	}
	if fe != nil {
		fields = append(fields, *fe)
	}
	if len(fields) > 0 {
		return KnowledgeBase{}, ValidationError{fields}
	}
	if err := s.nameFree(ctx, in.Name); err != nil {
		return KnowledgeBase{}, err
	}

	size, err := vectorSize(ctx, m, target)
	if err != nil {
		return KnowledgeBase{}, err
	}

	id, err := uuid.NewV7()
	if err != nil {
		return KnowledgeBase{}, err
	}
	if err := s.vectors.CreateCollection(ctx, id, size); err != nil {
		return KnowledgeBase{}, errors.Join(err, s.vectors.DropKnowledgeBase(context.WithoutCancel(ctx), id))
	}
	_, err = s.q.CreateKnowledgeBase(ctx, db.CreateKnowledgeBaseParams{
		ID: id, Name: in.Name, Description: in.Description, EmbeddingModelID: modelID, VectorSize: int32(size),
		ChunkSize: int32(in.ChunkSize), ChunkOverlap: int32(in.ChunkOverlap), Separator: in.Separator, ScoreThreshold: in.ScoreThreshold,
		SpeechToTextModelID: in.SpeechToTextModelID,
	})
	if err != nil {
		if dropErr := s.vectors.DropKnowledgeBase(context.WithoutCancel(ctx), id); dropErr != nil {
			return KnowledgeBase{}, errors.Join(err, dropErr)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return KnowledgeBase{}, s.nameTaken(ctx, in.Name)
		}
		return KnowledgeBase{}, fmt.Errorf("creating knowledge base: %w", err)
	}
	return s.Get(ctx, id)
}

// Update replaces the settings. The embedding Model changes through ChangeEmbeddingModel.
func (s *Service) Update(ctx context.Context, id uuid.UUID, in Settings) (KnowledgeBase, error) {
	fields, err := s.validate(ctx, &in)
	if err != nil {
		return KnowledgeBase{}, err
	}
	if len(fields) > 0 {
		return KnowledgeBase{}, ValidationError{fields}
	}
	n, err := s.q.UpdateKnowledgeBase(ctx, db.UpdateKnowledgeBaseParams{
		ID: id, Name: in.Name, Description: in.Description,
		ChunkSize: int32(in.ChunkSize), ChunkOverlap: int32(in.ChunkOverlap), Separator: in.Separator, ScoreThreshold: in.ScoreThreshold,
		SpeechToTextModelID: in.SpeechToTextModelID,
	})
	if isViolation(err, "23505") {
		return KnowledgeBase{}, s.nameTaken(ctx, in.Name)
	}
	if err != nil {
		return KnowledgeBase{}, fmt.Errorf("updating knowledge base: %w", err)
	}
	if n == 0 {
		return KnowledgeBase{}, ErrNotFound
	}
	return s.Get(ctx, id)
}

// Delete removes the Knowledge Base with its Documents and Chunks at once, and enqueues
// dropping its vectors, so a Qdrant outage neither blocks it nor orphans anything.
func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.WithTx(tx).DeleteKnowledgeBase(ctx, id)
		if err != nil {
			return fmt.Errorf("deleting knowledge base: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		if _, err := s.queue.InsertTx(ctx, tx, DropVectorsArgs{id}, nil); err != nil {
			return fmt.Errorf("enqueueing vector cleanup: %w", err)
		}
		return nil
	})
}

// DropVectors is the work of a DropVectorsArgs job.
func (s *Service) DropVectors(ctx context.Context, kbID uuid.UUID) error {
	if err := os.RemoveAll(s.knowledgeBaseDir(kbID)); err != nil {
		return fmt.Errorf("removing files: %w", err)
	}
	return s.vectors.DropKnowledgeBase(ctx, kbID)
}

// DocumentQuery selects a page of a Knowledge Base's Documents.
type DocumentQuery struct {
	Status   *string
	Filters  []string // each `key:op:value`, see documentFilter; all must hold
	Search   string   // case-insensitive substring of the title, filename or a text Metadata value
	TimeZone string   // IANA name whose days the created_at and updated_at filters compare; "" is UTC
	Cursor   *uuid.UUID
	Limit    int // clamped to 1..200
}

// ListDocuments returns a page of the Knowledge Base's Documents matching q, oldest first, and
// the cursor of the next page. This is the one query built by hand (ADR 0005).
func (s *Service) ListDocuments(ctx context.Context, kbID uuid.UUID, q DocumentQuery) ([]Document, *uuid.UUID, error) {
	fields, err := s.Fields(ctx, kbID)
	if err != nil {
		return nil, nil, err
	}
	var errs []FieldError
	tz := cmp.Or(q.TimeZone, "UTC")
	if _, err := time.LoadLocation(tz); err != nil || tz == "Local" {
		errs = append(errs, FieldError{"tz", "invalid_option", "tz must be an IANA time zone name, such as Europe/Moscow"})
		tz = "UTC"
	}
	args := []any{kbID}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	conds := []string{"d.kb_id = $1"}
	switch {
	case q.Status == nil:
	case *q.Status == "disabled": // shown for a ready Document that is not enabled, never stored
		conds = append(conds, "d.status = 'ready' AND NOT d.enabled")
	case *q.Status == "ready":
		conds = append(conds, "d.status = 'ready' AND d.enabled")
	default:
		conds = append(conds, "d.status = "+arg(*q.Status))
	}
	if q.Cursor != nil {
		conds = append(conds, "d.id > "+arg(*q.Cursor))
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		var textKeys []string
		for _, f := range fields {
			if f.Type == "text" {
				textKeys = append(textKeys, f.Key)
			}
		}
		p := arg("%" + escapeLike(search) + "%")
		conds = append(conds, "(d.title ILIKE "+p+" OR d.file_name ILIKE "+p+
			" OR EXISTS (SELECT 1 FROM jsonb_each_text(d.metadata) m WHERE m.key = ANY ("+arg(textKeys)+"::text[]) AND m.value ILIKE "+p+"))")
	}
	for _, f := range q.Filters {
		cond, fe := documentFilter(fields, f, tz, arg)
		if fe != nil {
			errs = append(errs, *fe)
			continue
		}
		conds = append(conds, cond)
	}
	if len(errs) > 0 {
		return nil, nil, ValidationError{errs}
	}
	limit := min(max(q.Limit, 1), 200)
	sql := `SELECT d.id, d.kb_id, d.title, d.content_hash, d.file_name, d.file_size, d.status, d.error, d.created_at, d.updated_at,
       d.external_id, d.metadata, d.enabled, (SELECT count(*) FROM chunks c WHERE c.document_id = d.id) AS chunk_count
FROM documents d WHERE ` + strings.Join(conds, " AND ") + " ORDER BY d.id LIMIT " + arg(limit+1)
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("listing documents: %w", err)
	}
	rs, err := pgx.CollectRows(rows, pgx.RowToStructByName[documentRow])
	if err != nil {
		return nil, nil, fmt.Errorf("listing documents: %w", err)
	}
	var next *uuid.UUID
	if len(rs) > limit {
		rs = rs[:limit]
		next = &rs[limit-1].ID
	}
	docs := make([]Document, len(rs))
	for i, r := range rs {
		if docs[i], err = toDocument(db.GetDocumentRow(r)); err != nil {
			return nil, nil, err
		}
	}
	return docs, next, nil
}

// documentRow is a row of ListDocuments, decoded by column name.
type documentRow struct {
	ID          uuid.UUID `db:"id"`
	KbID        uuid.UUID `db:"kb_id"`
	Title       string    `db:"title"`
	ContentHash []byte    `db:"content_hash"`
	FileName    *string   `db:"file_name"`
	FileSize    *int64    `db:"file_size"`
	Status      string    `db:"status"`
	Error       *string   `db:"error"`
	CreatedAt   time.Time `db:"created_at"`
	UpdatedAt   time.Time `db:"updated_at"`
	ExternalID  *string   `db:"external_id"`
	Metadata    []byte    `db:"metadata"`
	Enabled     bool      `db:"enabled"`
	ChunkCount  int64     `db:"chunk_count"`
}

// DocumentOptions are what the public API adds to writing a Document.
type DocumentOptions struct {
	ExternalID *string
	// Complete refuses Metadata without a value for every required field (422 required), where
	// the Document would otherwise be needs_metadata: the public API never makes one.
	Complete bool
}

// AnyKnowledgeBase, passed as the kbID of an operation on a Document, reaches the Document in
// whichever Knowledge Base it is (the internal API). Any other kbID is a scope: a Document of
// another Knowledge Base is ErrNotFound (the public API).
var AnyKnowledgeBase = uuid.Nil

// checkExternalID checks an External ID as given, never trimmed: an outside system's own key.
func checkExternalID(id *string) []FieldError {
	switch {
	case id == nil:
		return nil
	case strings.TrimSpace(*id) == "":
		return []FieldError{{"external_id", "invalid_format", "external_id must not be blank"}}
	case utf8.RuneCountInString(*id) > maxExternalID:
		return []FieldError{{"external_id", "too_long", fmt.Sprintf("external_id is at most %d characters", maxExternalID)}}
	}
	return nil
}

const maxExternalID = 255

// CreateTextDocument stores a raw-text Document with its Metadata, and enqueues its indexing in
// the same transaction; without a required value it is needs_metadata and waits.
func (s *Service) CreateTextDocument(ctx context.Context, kbID uuid.UUID, title, text string, metadata map[string]any, opts DocumentOptions) (Document, error) {
	title = strings.TrimSpace(title)
	fields := checkExternalID(opts.ExternalID)
	if title == "" {
		fields = append(fields, FieldError{"title", "required", "title must not be blank"})
	}
	if strings.TrimSpace(text) == "" {
		fields = append(fields, FieldError{"text", "required", "text must not be blank"})
	}
	schema, err := s.Fields(ctx, kbID)
	if err != nil {
		return Document{}, err
	}
	if _, errs := checkDocumentMetadata(schema, metadata, opts.Complete); len(fields)+len(errs) > 0 {
		return Document{}, ValidationError{append(fields, errs...)}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Document{}, fmt.Errorf("generating the document id: %w", err)
	}
	p := db.CreateDocumentParams{ID: id, KbID: kbID, Title: title, Text: text, ContentHash: sha256Sum(text), ExternalID: opts.ExternalID}
	if err := s.insertDocument(ctx, p, metadata, false, opts.Complete); err != nil {
		return Document{}, err
	}
	return s.GetDocument(ctx, id)
}

// insertDocument creates a Document as insertTx does. A Document with the same content in the
// Knowledge Base makes it ErrDuplicate, and one with the same External ID ErrExternalIDTaken; the
// unique indexes decide, so of two concurrent identical uploads exactly one wins.
func (s *Service) insertDocument(ctx context.Context, p db.CreateDocumentParams, metadata map[string]any, audio, requireComplete bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		inserted, err := s.insertTx(ctx, tx, p, metadata, audio, requireComplete)
		if err != nil || inserted {
			return err
		}
		q := s.q.WithTx(tx) // the conflicting row has committed: CreateDocument waited for it
		if p.ExternalID != nil {
			existing, err := q.GetDocumentByExternalID(ctx, db.GetDocumentByExternalIDParams{KbID: p.KbID, ExternalID: p.ExternalID})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("loading the document with the external id: %w", err)
			}
			return ErrExternalIDTaken{existing}
		}
		existing, err := q.GetDocumentByContentHash(ctx, db.GetDocumentByContentHashParams{KbID: p.KbID, ContentHash: p.ContentHash})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("loading the duplicate: %w", err)
		}
		return ErrDuplicate{existing}
	})
}

// insertTx creates, in tx, a Document with metadata, checked against the schema it commits under,
// and enqueues its next job: transcription for audio, else indexing, or none when a required value
// is missing (it is needs_metadata). false when a unique index refused it (see CreateDocument).
// requireComplete: see DocumentOptions.Complete.
func (s *Service) insertTx(ctx context.Context, tx pgx.Tx, p db.CreateDocumentParams, metadata map[string]any, audio, requireComplete bool) (bool, error) {
	q := s.q.WithTx(tx)
	fields, err := lockedFields(ctx, q, p.KbID)
	if err != nil {
		return false, err
	}
	clean, errs := checkDocumentMetadata(fields, metadata, requireComplete)
	if len(errs) > 0 {
		return false, ValidationError{errs}
	}
	if p.Metadata, err = json.Marshal(clean); err != nil {
		return false, err
	}
	var job river.JobArgs
	switch p.Status = "queued"; {
	case audio: // transcribed first either way; the index job holds it back
		job = TranscribeDocumentArgs{p.ID}
	case complete(fields, clean):
		job = IndexDocumentArgs{p.ID}
	default:
		p.Status = "needs_metadata"
	}
	_, err = q.CreateDocument(ctx, p)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case isViolation(err, "23503"):
		return false, ErrNotFound
	case err != nil:
		return false, fmt.Errorf("creating document: %w", err)
	}
	if job != nil {
		if _, err := s.queue.InsertTx(ctx, tx, job, nil); err != nil {
			return false, fmt.Errorf("enqueueing %s: %w", job.Kind(), err)
		}
	}
	return true, nil
}

func (s *Service) GetDocument(ctx context.Context, id uuid.UUID) (Document, error) {
	r, err := s.q.GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	if err != nil {
		return Document{}, fmt.Errorf("loading document: %w", err)
	}
	return toDocument(r)
}

// ListChunks returns up to limit Chunks (clamped to 1..500) after the position cursor, in
// text order, and the cursor of the next page. kbID: see AnyKnowledgeBase.
func (s *Service) ListChunks(ctx context.Context, kbID, documentID uuid.UUID, cursor *int, limit int) ([]Chunk, *int, error) {
	if _, err := s.DocumentOf(ctx, kbID, documentID); err != nil {
		return nil, nil, err
	}
	limit = min(max(limit, 1), 500)
	var c *int32
	if cursor != nil {
		v := int32(*cursor)
		c = &v
	}
	rows, err := s.q.ListChunks(ctx, db.ListChunksParams{DocumentID: documentID, Cursor: c, Lim: int32(limit + 1)})
	if err != nil {
		return nil, nil, fmt.Errorf("listing chunks: %w", err)
	}
	var next *int
	if len(rows) > limit {
		rows = rows[:limit]
		p := int(rows[limit-1].Position)
		next = &p
	}
	out := make([]Chunk, len(rows))
	for i, r := range rows {
		out[i] = toChunk(r)
	}
	return out, next, nil
}

func toChunk(r db.ListChunksRow) Chunk {
	return Chunk{r.ID, int(r.Position), r.Text, int(r.TokenCount), hex.EncodeToString(r.TextHash), r.Enabled}
}

// switchRetries and switchRetryWait bound how long a search waits out a collection switch.
const (
	switchRetries   = 3
	switchRetryWait = 100 * time.Millisecond
)

// rrfK damps reciprocal rank fusion: a Chunk at rank r in its Knowledge Base scores 1/(rrfK+r).
const rrfK = 60

// Retrieve returns up to topK Chunks of ready Documents most relevant to query. Each
// Knowledge Base is searched with its own embedding Model and score threshold; the
// lists are merged by rank (RRF), since scores of different Models don't compare (ADR 0004).
// Hits are checked against Postgres, so a vector whose Chunk is gone, or whose Document
// is not ready, is dropped before ranking. Chunks with the same text hash are collapsed into
// one Hit, its best-ranked, listing every Document they were found in, before the cut to topK.
// Each Hit keeps its own similarity score. Only Documents matching the static and extracted
// filters are searched, per Knowledge Base: one without a static condition's field skips that
// condition, and one without an extracted condition's field is not searched (see searchConditions).
// extracted takes any strict filter, such as an API caller's, whose System Field conditions are
// matched in Postgres to Document ids: a Knowledge Base where none matches is not searched.
func (s *Service) Retrieve(ctx context.Context, kbIDs []uuid.UUID, query string, topK int, static, extracted []Condition) (_ []Hit, err error) {
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err() // the caller left; not a failure of ours
		}
	}()
	hits, err := s.retrieve(ctx, kbIDs, query, topK, static, extracted)
	// A switch to a new collection (ADR 0004) moves the alias a moment before the Knowledge Base
	// row names the new Model, and Qdrant refuses the old Model's vector meanwhile: read the
	// settings again once the switch is through. Search keeps working throughout.
	// ponytail: Models of equal dimension are not refused, so a search in that moment gets the
	// old Model's vector scored against the new one's; search the collection named with the Model
	// in one row read if that ever matters (it gives up reaching it only through the alias).
	for try := 0; vector.IsWrongDimension(err) && try < switchRetries; try++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(switchRetryWait):
		}
		hits, err = s.retrieve(ctx, kbIDs, query, topK, static, extracted)
	}
	return hits, err
}

func (s *Service) retrieve(ctx context.Context, kbIDs []uuid.UUID, query string, topK int, static, extracted []Condition) ([]Hit, error) {
	kbs, err := s.q.ListSearchSettings(ctx, kbIDs)
	if err != nil {
		return nil, fmt.Errorf("loading search settings: %w", err)
	}
	fields, err := fieldsOf(ctx, s.q, kbIDs...)
	if err != nil {
		return nil, err
	}
	schemas := map[uuid.UUID][]Field{}
	for _, f := range fields {
		schemas[f.KnowledgeBaseID] = append(schemas[f.KnowledgeBaseID], f)
	}
	queryVecs := map[uuid.UUID][]float32{}          // by embedding Model: embed once per Model
	lists := make([][]vector.Hit, len(kbs))         // per Knowledge Base, best first
	kbVecs := make([][]float32, len(kbs))           // the question's, per Knowledge Base
	kbConds := make([][]vector.Condition, len(kbs)) // the filter, per Knowledge Base
	var ids []uuid.UUID
	for i, kb := range kbs {
		var ok bool
		if kbConds[i], ok = searchConditions(schemas[kb.ID], static, extracted); !ok {
			continue // nothing in it can match: an empty list, never searched deeper
		}
		docIDs, all, err := s.documentIDs(ctx, kb.ID, extracted)
		if err != nil {
			return nil, err
		}
		if !all && len(docIDs) == 0 {
			continue
		}
		if !all {
			kbConds[i] = append(kbConds[i], vector.Condition{Type: "document_id", Value: docIDs})
		}
		vec, ok := queryVecs[kb.EmbeddingModelID]
		if !ok {
			m, target, err := s.providers.Resolve(ctx, kb.EmbeddingModelID)
			if err != nil {
				return nil, fmt.Errorf("resolving the embedding model: %w", err)
			}
			vecs, err := provider.Embed(ctx, target, []string{query})
			if err != nil {
				return nil, ErrEmbedding{fmt.Sprintf("could not embed the question with %s: %s", m.Name, embedReason(err)), err}
			}
			vec, queryVecs[kb.EmbeddingModelID] = vecs[0], vecs[0]
		}
		kbVecs[i] = vec
		if lists[i], err = s.vectors.Search(ctx, kb.ID, vec, topK*2, kb.ScoreThreshold, kbConds[i]); err != nil {
			return nil, err
		}
		for _, h := range lists[i] {
			ids = append(ids, h.ChunkID)
		}
	}

	byID := map[uuid.UUID]db.ListReadyChunksRow{} // the hits that passed the check
	checked := map[uuid.UUID]bool{}
	check := func(ids []uuid.UUID) error {
		rows, err := s.q.ListReadyChunks(ctx, ids)
		if err != nil {
			return fmt.Errorf("checking hits: %w", err)
		}
		for _, id := range ids {
			checked[id] = true
		}
		for _, r := range rows {
			byID[r.ID] = r
		}
		return nil
	}
	if err := check(ids); err != nil {
		return nil, err
	}
	distinct := func(list []vector.Hit) int {
		texts := map[string]bool{}
		for _, h := range list {
			if r, ok := byID[h.ChunkID]; ok {
				texts[string(r.TextHash)] = true
			}
		}
		return len(texts)
	}
	// Stale points, or copies of one text (boilerplate in many Documents), can fill a Knowledge
	// Base's page and leave it short of topK texts: search it deeper, in rounds that double the
	// page of every such Knowledge Base, checking each round's new hits in one more query.
	// ponytail: at most topK*8 points per Knowledge Base, so at most two rounds (three checks in
	// all, one on the common path); past that a short list stays short.
	limits := make([]int, len(kbs))
	for i := range limits {
		limits[i] = topK * 2
	}
	for {
		var unchecked []uuid.UUID
		for i, kb := range kbs {
			if len(lists[i]) < limits[i] || limits[i] >= topK*8 || distinct(lists[i]) >= topK {
				continue
			}
			limits[i] *= 2
			if lists[i], err = s.vectors.Search(ctx, kb.ID, kbVecs[i], limits[i], kb.ScoreThreshold, kbConds[i]); err != nil {
				return nil, err
			}
			for _, h := range lists[i] {
				if !checked[h.ChunkID] {
					unchecked = append(unchecked, h.ChunkID)
				}
			}
		}
		if len(unchecked) == 0 {
			break
		}
		if err := check(unchecked); err != nil {
			return nil, err
		}
	}

	type ranked struct {
		doc HitDocument
		rrf float64
		kb  int // index in kbs
	}
	type fused struct {
		hit  Hit
		rrf  float64
		kb   int
		docs []ranked // each Document's best occurrence
	}
	var all []fused
	byHash := map[string]int{} // index in all
	for i, list := range lists {
		rank, seen := 0, map[string]bool{}
		for _, h := range list {
			r, ok := byID[h.ChunkID]
			if !ok {
				continue
			}
			meta, err := display(schemas[r.KbID], r.Metadata)
			if err != nil {
				return nil, err
			}
			doc := HitDocument{r.DocumentID, r.KbID, r.DocumentTitle, meta}
			key := string(r.TextHash)
			if !seen[key] { // a duplicate within the Knowledge Base shares the first one's rank
				seen[key] = true
				rank++
			}
			o := ranked{doc, 1 / float64(rrfK+rank), i}
			j, ok := byHash[key]
			if !ok {
				byHash[key] = len(all)
				all = append(all, fused{Hit{r.ID, doc, r.Text, h.Score, imageIDs(r.Text, r.ImageIds), nil, 0}, o.rrf, i, []ranked{o}})
				continue
			}
			// Collapse: the better-ranked one stands for all (ties keep the earlier one); its rank,
			// not a sum, so a text isn't boosted for being in several places. Lists are best first,
			// so a Document's first occurrence is its best.
			prev := &all[j]
			if !slices.ContainsFunc(prev.docs, func(d ranked) bool { return d.doc.DocumentID == doc.DocumentID }) {
				prev.docs = append(prev.docs, o)
			}
			if o.rrf > prev.rrf {
				prev.hit, prev.rrf, prev.kb = Hit{r.ID, doc, r.Text, h.Score, imageIDs(r.Text, r.ImageIds), nil, 0}, o.rrf, i
			}
		}
	}
	// Equal RRF means equal ranks in different Knowledge Bases: the older one goes first
	// (kbs are in creation order), since raw scores of different Models don't compare.
	bestFirst := func(a, b ranked) int { return cmp.Or(cmp.Compare(b.rrf, a.rrf), cmp.Compare(a.kb, b.kb)) }
	for i := range all {
		slices.SortStableFunc(all[i].docs, bestFirst) // the first is the hit's own Document
		for _, d := range all[i].docs[:min(maxDocuments, len(all[i].docs))] {
			all[i].hit.Documents = append(all[i].hit.Documents, d.doc)
		}
		all[i].hit.DocumentsTotal = len(all[i].docs)
	}
	slices.SortStableFunc(all, func(a, b fused) int { return bestFirst(ranked{rrf: a.rrf, kb: a.kb}, ranked{rrf: b.rrf, kb: b.kb}) })
	out := []Hit{}
	for _, f := range all[:min(topK, len(all))] {
		out = append(out, f.hit)
	}
	return out, nil
}

// errPermanent marks an indexing failure that retrying cannot fix.
type errPermanent struct{ reason string }

func (e errPermanent) Error() string { return e.reason }

// IndexDocument is the work of an IndexDocumentArgs job. When indexing fails for good, or
// on the job's last attempt, it marks the Document failed with a reason and cancels the
// job; other failures are returned so River retries them.
func (s *Service) IndexDocument(ctx context.Context, id uuid.UUID, lastAttempt bool) error {
	var on started // known once indexing started
	err := s.index(ctx, id, &on, lastAttempt)
	return s.settle(ctx, id, on, err, lastAttempt, "indexing took too long and was stopped")
}

// started is what a job started working on: the Document's Knowledge Base and the content hash
// of its version then. Zero when the job never started on it.
type started struct {
	kbID  uuid.UUID
	hash  []byte
	wrote bool // it began writing vectors
}

// TranscribeDocument is the work of a TranscribeDocumentArgs job. A failure is settled as
// IndexDocument settles one, except that running out of time is final: a recording that took
// the whole timeout would take it again.
func (s *Service) TranscribeDocument(ctx context.Context, id uuid.UUID, lastAttempt bool) error {
	var on started // known once transcription started
	err := s.transcribe(ctx, id, &on)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	return s.settle(ctx, id, on, err, lastAttempt || timedOut, "transcribing the audio did not finish in time and was stopped")
}

// settle decides what a job's err means for the Document id, of the version the job started on.
// A failure fails only that version: a job of a version replaced since leaves the new one alone.
// timeoutReason is the job's failure reason when its time ran out.
func (s *Service) settle(ctx context.Context, id uuid.UUID, on started, err error, lastAttempt bool, timeoutReason string) error {
	if err == nil {
		return nil
	}
	if on.wrote {
		// Stopped mid-write, perhaps cancelled by a new version: see reindexIfReplaced.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		rerr := pgx.BeginFunc(rctx, s.pool, func(tx pgx.Tx) error { return s.reindexIfReplaced(rctx, tx, id, on.hash) })
		if rerr != nil {
			return errors.Join(err, rerr)
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		// The worker is shutting down: work the job again at the next start, without using up an attempt.
		return river.JobSnooze(0)
	}
	var perm errPermanent
	if !errors.As(err, &perm) && !lastAttempt {
		return err
	}
	reason := embedReason(err)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = timeoutReason
	}
	// The job's context may be what ran out; recording the failure gets its own.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// A failed Document keeps no Chunks, as some may have been stored without their vectors,
	// and no Images.
	var superseded bool
	ferr := pgx.BeginFunc(fctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.FinishIndexing(fctx, db.FinishIndexingParams{ID: id, Status: "failed", Error: &reason, ContentHash: on.hash})
		if err != nil {
			return err
		}
		if superseded = n == 0; superseded {
			return nil // deleted, or replaced by a version its own job indexes
		}
		if err := q.DeleteDocumentImages(fctx, id); err != nil {
			return err
		}
		return q.DeleteChunksFrom(fctx, db.DeleteChunksFromParams{DocumentID: id, Position: 0})
	})
	if ferr == nil && !superseded && on.kbID != uuid.Nil {
		ferr = s.removeImages(on.kbID, id)
	}
	if ferr != nil {
		return errors.Join(err, ferr)
	}
	return river.JobCancel(err)
}

// The error of a Document whose transcription, or indexing, stopped and won't resume.
const (
	InterruptedTranscriptionReason = "transcription was interrupted; upload the audio again"
	InterruptedIndexingReason      = "indexing was interrupted; add the Document again"
)

// FailInterruptedWork fails interrupted re-indexes (see failInterruptedReindexes), and marks failed, without Chunks, every queued, transcribing or indexing
// Document that no index_document or transcribe_document job will work any more: its job was discarded because the process
// died during the last attempt, or finished without settling the status. A job still
// running in a dead process is first rescued by River, after an hour.
// River's tables are outside sqlc's schema, so this is plain SQL (ADR 0005).
func (s *Service) FailInterruptedWork(ctx context.Context) (int64, error) {
	rows, err := s.pool.Query(ctx, `
WITH failed AS (
    UPDATE documents d SET status = 'failed', updated_at = now(),
        error = CASE WHEN d.status = 'transcribing' THEN $2 ELSE $1 END
    WHERE d.status IN ('queued', 'transcribing', 'indexing')
      AND NOT EXISTS (
          SELECT 1 FROM river_job j
          WHERE j.kind IN ('index_document', 'transcribe_document') AND j.args->>'document_id' = d.id::text
            AND j.state NOT IN ('completed', 'cancelled', 'discarded'))
    RETURNING d.id, d.kb_id
), _ AS (
    DELETE FROM chunks WHERE document_id IN (SELECT id FROM failed)
), __ AS (
    DELETE FROM images WHERE document_id IN (SELECT id FROM failed)
)
SELECT id, kb_id FROM failed`, InterruptedIndexingReason, InterruptedTranscriptionReason)
	if err != nil {
		return 0, fmt.Errorf("failing interrupted work: %w", err)
	}
	failed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ ID, KbID uuid.UUID }])
	if err != nil {
		return 0, fmt.Errorf("failing interrupted work: %w", err)
	}
	// The rows are committed: try every folder, and report the count either way.
	errs := []error{s.failInterruptedReindexes(ctx)}
	for _, d := range failed {
		errs = append(errs, s.removeImages(d.KbID, d.ID))
	}
	return int64(len(failed)), errors.Join(errs...)
}

// startIndexing runs StartIndexing under the schema lock, so its decision to hold the Document
// back sees the same required fields as a schema change releasing it. ErrNotFound or
// pgx.ErrNoRows when the Document or its Knowledge Base is gone.
func (s *Service) startIndexing(ctx context.Context, id uuid.UUID) (doc db.StartIndexingRow, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		d, err := q.GetDocumentPayload(ctx, id)
		if err != nil {
			return err
		}
		if _, err := lockedFields(ctx, q, d.KbID); err != nil {
			return err
		}
		doc, err = q.StartIndexing(ctx, id)
		return err
	})
	return doc, err
}

// index indexes the Document id, setting *kbID to its Knowledge Base once it has started.
func (s *Service) index(ctx context.Context, id uuid.UUID, on *started, lastAttempt bool) (err error) {
	doc, err := s.startIndexing(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrNotFound) || err == nil && doc.Status == "needs_metadata" {
		return nil // deleted since the job was enqueued, or it waits for required Metadata
	}
	if err != nil {
		return fmt.Errorf("starting indexing: %w", err)
	}
	*on = started{kbID: doc.KbID, hash: doc.ContentHash}
	text := extract.Disarm(doc.Text) // raw text or a Transcript: a typed marker is not an Image
	var images []extract.Image
	extracted := doc.FileName != nil && !provider.IsAudio(*doc.FileName)
	if extracted {
		res, err := s.extract(ctx, s.originalPath(doc.KbID, id, doc.Original), *doc.FileName)
		if err != nil {
			return err
		}
		if res.ImagesErr != nil {
			s.logger.WarnContext(ctx, "the PDF's images were not all extracted; its text is indexed", "document_id", id, "error", res.ImagesErr)
		}
		if res.ImagesDropped > 0 {
			s.logger.WarnContext(ctx, "some of the PDF's images were dropped, past its caps or what pdfimages may write", "document_id", id, "dropped", res.ImagesDropped,
				"max_images", s.limits.MaxPDFImages, "max_image_bytes", s.limits.MaxPDFImageBytes)
		}
		text, images = res.Text, res.Images
	}
	chunks := chunk.Split(text, int(doc.ChunkSize), int(doc.ChunkOverlap), doc.Separator)
	if len(chunks) == 0 {
		return errPermanent{"the text has nothing to index"}
	}
	// Before any file or vector is written: A Document deleted meanwhile, whose delete job
	// may have run before they were, leaves none of them behind, however this run ends; the job's
	// own error no longer matters then.
	// ponytail: a crash before this check leaves the files until the Knowledge Base is deleted;
	// sweep docs/ dirs without a row in the reconcile if that ever matters.
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, gerr := s.q.GetDocumentPayload(cctx, id)
		switch {
		case errors.Is(gerr, pgx.ErrNoRows):
			err = s.RemoveDocument(cctx, doc.KbID, id, lastAttempt)
		case gerr != nil && err == nil:
			err = fmt.Errorf("checking the document still exists: %w", gerr)
		}
	}()
	// Files before rows: a row never points at a missing file, and a file left by a failure
	// is reused or removed by the next run.
	if err := s.writeImages(doc.KbID, id, images); err != nil {
		return err
	}

	inputs := make([]string, len(chunks))
	for i, c := range chunks {
		inputs[i] = chunk.EmbedText(c.Text)
	}
	// By embedding Model: a re-index writes the vectors of another into the collection it builds.
	vecs := map[uuid.UUID][][]float32{}
	if vecs[doc.EmbeddingModelID], err = s.embedTexts(ctx, doc.EmbeddingModelID, inputs); err != nil {
		return err
	}

	p := db.UpsertChunksParams{DocumentID: id}
	for i, c := range chunks {
		p.Positions = append(p.Positions, int32(i))
		p.Texts = append(p.Texts, c.Text)
		p.TextHashes = append(p.TextHashes, c.Hash)
		p.TokenCounts = append(p.TokenCounts, int32(c.Tokens))
	}
	points := make([]vector.Point, len(chunks))
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		// A new version replaced the content meanwhile, and its own job indexes it: this one's
		// Chunks are stale. (Replacing cancels this job too; this catches it before it notices.)
		if cur, err := q.LockDocumentContent(ctx, id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("checking the document's content: %w", err)
		} else if err == nil && !bytes.Equal(cur.ContentHash, doc.ContentHash) {
			return errSuperseded
		}
		if extracted {
			if err := q.SetDocumentText(ctx, db.SetDocumentTextParams{ID: id, Text: text}); err != nil {
				return fmt.Errorf("storing the extracted text: %w", err)
			}
			ip := db.SetDocumentImagesParams{DocumentID: id, Ids: []uuid.UUID{}}
			for _, img := range images {
				ip.Ids, ip.Mimes, ip.Sizes = append(ip.Ids, img.ID), append(ip.Mimes, img.MIME), append(ip.Sizes, int64(len(img.Data)))
				ip.Sha256s, ip.Widths, ip.Heights = append(ip.Sha256s, img.SHA256), append(ip.Widths, int32(img.Width)), append(ip.Heights, int32(img.Height))
			}
			if err := q.SetDocumentImages(ctx, ip); err != nil {
				return fmt.Errorf("storing images: %w", err)
			}
		}
		rows, err := q.UpsertChunks(ctx, p)
		if err != nil {
			return fmt.Errorf("storing chunks: %w", err)
		}
		for _, r := range rows {
			points[r.Position] = vector.Point{ChunkID: r.ID, DocumentID: id, Enabled: r.Enabled}
		}
		return q.DeleteChunksFrom(ctx, db.DeleteChunksFromParams{DocumentID: id, Position: int32(len(chunks))})
	})
	if isViolation(err, "23503") || errors.Is(err, errSuperseded) {
		return nil // the Document, or its Knowledge Base, was deleted mid-way (the deferred cleanup runs), or replaced
	}
	if err != nil {
		return err
	}
	if err := s.dropStaleImages(doc.KbID, id, images); err != nil {
		return err
	}

	// The vectors carry the Metadata and enabled as of now; finishing re-syncs them if they change meanwhile.
	cur, err := s.q.GetDocumentPayload(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted meanwhile: the deferred cleanup runs
	}
	if err != nil {
		return fmt.Errorf("loading metadata: %w", err)
	}
	var metadata map[string]any
	if err := json.Unmarshal(cur.Metadata, &metadata); err != nil {
		return fmt.Errorf("decoding metadata: %w", err)
	}
	keep := make([]uuid.UUID, len(points))
	for i := range points {
		points[i].Metadata = metadata
		points[i].Enabled = points[i].Enabled && cur.Enabled
		keep[i] = points[i].ChunkID
	}
	on.wrote = true
	err = s.eachCollection(ctx, doc.KbID, lastAttempt, func(col vector.Collection, modelID uuid.UUID) error {
		v, ok := vecs[modelID]
		if !ok {
			var err error
			if v, err = s.embedTexts(ctx, modelID, inputs); err != nil {
				return err
			}
			vecs[modelID] = v
		}
		for i := range points {
			points[i].Vector = v[i]
		}
		if err := s.vectors.Upsert(ctx, col, points); err != nil {
			return err
		}
		return s.vectors.DeleteDocumentExcept(ctx, col, id, keep)
	})
	if vector.IsRejected(err) {
		return errPermanent{fmt.Sprintf("storing the vectors failed: %s", err)}
	}
	if err != nil {
		return err
	}
	// A version that replaced the content after the check above may already be indexed, and these
	// vectors then overwrote some of its own: finishing sees the new content and indexes it again.
	return s.finishIndexed(ctx, doc.KbID, id, doc.ContentHash, cur.Metadata, cur.Enabled)
}

// reindexIfReplaced indexes the Document once more, in tx, if its content is no longer hash: a job
// that wrote vectors of that version may have written them over the new version's, whose own job
// may be done already. Indexing again after those writes leaves the vectors matching Postgres.
// The row stays locked until tx ends, so a version replacing it meanwhile either comes first, and
// is the one indexed, or comes after and cancels this job with the others.
func (s *Service) reindexIfReplaced(ctx context.Context, tx pgx.Tx, id uuid.UUID, hash []byte) error {
	cur, err := s.q.WithTx(tx).LockDocumentContent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && bytes.Equal(cur.ContentHash, hash) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking the document's content: %w", err)
	}
	if cur.NoText && cur.FileName != nil && provider.IsAudio(*cur.FileName) {
		return nil // audio not transcribed yet: the job after its transcription indexes it
	}
	if _, err := s.queue.InsertTx(ctx, tx, IndexDocumentArgs{id}, nil); err != nil {
		return fmt.Errorf("enqueueing indexing: %w", err)
	}
	return nil
}

// errSuperseded stops an index job whose Document got new content: the new version's job indexes it.
var errSuperseded = errors.New("the document's content was replaced")

// finishIndexed makes the indexed Document ready, or needs_metadata when a required field was
// added meanwhile, under the schema lock. If its Metadata or enabled changed since its vectors
// were written with indexed and enabled, a payload sync follows: a sync that ran meanwhile may
// have been overwritten. If its content is no longer contentHash, the vectors just written may
// have overwritten the new version's (see reindexIfReplaced).
func (s *Service) finishIndexed(ctx context.Context, kbID, id uuid.UUID, contentHash, indexed []byte, enabled bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := lockedFields(ctx, q, kbID); errors.Is(err, ErrNotFound) {
			return nil // the Knowledge Base was deleted meanwhile
		} else if err != nil {
			return err
		}
		r, err := q.FinishIndexed(ctx, db.FinishIndexedParams{ID: id, ContentHash: contentHash, IndexedMetadata: indexed, IndexedEnabled: enabled})
		if errors.Is(err, pgx.ErrNoRows) { // deleted, failed by the interrupted-work sweep, or replaced
			return s.reindexIfReplaced(ctx, tx, id, contentHash)
		}
		if err != nil {
			return fmt.Errorf("finishing indexing: %w", err)
		}
		if r.Changed || r.Status == "needs_metadata" { // the vectors were written searchable
			return s.enqueue(ctx, tx, []uuid.UUID{id}, nil)
		}
		return nil
	})
}

// refused reports whether the provider refused a request for good: retrying won't help.
func refused(up *provider.UpstreamError) bool {
	return up.Status/100 == 4 && up.Status != 408 && up.Status != 429
}

// validate trims the settings and checks what the OpenAPI schema cannot, including that
// the speech-to-text Model is one.
func (s *Service) validate(ctx context.Context, in *Settings) ([]FieldError, error) {
	fields := validateSettings(in)
	if in.SpeechToTextModelID == nil {
		return fields, nil
	}
	m, err := s.providers.Model(ctx, *in.SpeechToTextModelID)
	switch {
	case errors.Is(err, provider.ErrNotFound):
		fields = append(fields, FieldError{"speech_to_text_model_id", "invalid_option", "no Model has this id"})
	case err != nil:
		return nil, err
	case m.Type != provider.TypeSpeechToText:
		fields = append(fields, FieldError{"speech_to_text_model_id", "not_applicable", fmt.Sprintf("%s is a %s Model; pick a speech-to-text Model", m.Name, m.Type)})
	}
	return fields, nil
}

func validateSettings(in *Settings) []FieldError {
	var fields []FieldError
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Name == "" {
		fields = append(fields, FieldError{"name", "required", "name must not be blank"})
	}
	if in.ChunkOverlap >= in.ChunkSize {
		fields = append(fields, FieldError{"chunk_overlap", "out_of_range", "chunk_overlap must be below chunk_size"})
	}
	return fields
}

func warnings(chunkSize int, maxInputTokens *int32) []Warning {
	out := []Warning{}
	if maxInputTokens != nil && chunkSize > int(*maxInputTokens) {
		out = append(out, Warning{"chunk_exceeds_model_limit", "chunk_size", fmt.Sprintf(
			"chunk_size %d is above the embedding Model's max input of %d tokens, so long Chunks may be truncated or refused", chunkSize, *maxInputTokens)})
	}
	return out
}

// embedReason describes a failed model call in words an Admin can act on.
func embedReason(err error) string {
	var up *provider.UpstreamError
	var perm errPermanent
	switch {
	case errors.As(err, &perm):
		return perm.reason
	case errors.As(err, &up):
		return up.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "the provider did not answer in time"
	default:
		return err.Error()
	}
}

// nameFree returns ErrNameTaken when a Knowledge Base has the name.
func (s *Service) nameFree(ctx context.Context, name string) error {
	id, err := s.q.GetKnowledgeBaseByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("loading knowledge base by name: %w", err)
	}
	return ErrNameTaken{id}
}

func (s *Service) nameTaken(ctx context.Context, name string) error {
	if err := s.nameFree(ctx, name); err != nil {
		return err
	}
	return ErrNameTaken{}
}

// imageIDs are the ids of the markers in text that name one of the Document's Images.
func imageIDs(text string, documentImages []uuid.UUID) []uuid.UUID {
	return slices.DeleteFunc(extract.ImageIDs(text), func(id uuid.UUID) bool { return !slices.Contains(documentImages, id) })
}

func sha256Sum(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func isViolation(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}

func toKnowledgeBase(r db.KnowledgeBase, maxInputTokens *int32, docs int64) KnowledgeBase {
	kb := KnowledgeBase{
		ID: r.ID, EmbeddingModelID: r.EmbeddingModelID, VectorSize: int(r.VectorSize),
		Settings: Settings{
			Name: r.Name, Description: r.Description, ChunkSize: int(r.ChunkSize), ChunkOverlap: int(r.ChunkOverlap),
			Separator: r.Separator, ScoreThreshold: r.ScoreThreshold, SpeechToTextModelID: r.SpeechToTextModelID,
		},
		DocumentCount: int(docs), Warnings: warnings(int(r.ChunkSize), maxInputTokens),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	switch {
	case r.ReindexModelID != nil:
		kb.Reindex = &Reindex{"running", r.ReindexModelID, int(r.ReindexDone), int(r.ReindexTotal), nil}
	case r.ReindexError != nil:
		kb.Reindex = &Reindex{"failed", nil, int(r.ReindexDone), int(r.ReindexTotal), r.ReindexError}
	}
	return kb
}

func toDocument(r db.GetDocumentRow) (Document, error) {
	d := Document{
		ID: r.ID, KnowledgeBaseID: r.KbID, Title: r.Title, Status: r.Status, Enabled: r.Enabled, Error: r.Error,
		ChunkCount: int(r.ChunkCount), ContentHash: hex.EncodeToString(r.ContentHash), FileName: r.FileName, FileSize: r.FileSize,
		ExternalID: r.ExternalID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if err := json.Unmarshal(r.Metadata, &d.Metadata); err != nil {
		return Document{}, fmt.Errorf("decoding metadata of %s: %w", r.ID, err)
	}
	if d.Status == "ready" && !d.Enabled {
		d.Status = "disabled"
	}
	return d, nil
}
