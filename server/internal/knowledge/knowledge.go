// Package knowledge owns Knowledge Bases, their Documents and Chunks, and indexing:
// a Document change commits together with its River job, and the job splits, embeds
// and writes the vectors.
package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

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
	CreatedAt     time.Time
	UpdatedAt     time.Time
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
	Status          string
	Error           *string
	ChunkCount      int
	ContentHash     string // hex sha256 of the uploaded file's bytes, or of the raw text
	FileName        *string
	FileSize        *int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type Chunk struct {
	ID         uuid.UUID
	Position   int
	Text       string
	TokenCount int
	TextHash   string // hex
}

// Hit is a Chunk retrieval found, with its similarity to the query. The json names are
// how chat stores it in the logs, so keep them.
type Hit struct {
	ChunkID         uuid.UUID `json:"chunk_id"`
	DocumentID      uuid.UUID `json:"document_id"`
	KnowledgeBaseID uuid.UUID `json:"knowledge_base_id"`
	DocumentTitle   string    `json:"document_title"`
	Text            string    `json:"text"` // with its Image markers
	Score           float32   `json:"score"`
	// ImageIDs are the Images whose markers are in Text, in order. Absent from snapshots
	// stored before Images existed.
	ImageIDs []uuid.UUID `json:"image_ids,omitempty"`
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
}

// New takes the root of the files volume, where uploaded originals are kept, and the limits
// of extracting their text.
func New(pool *pgxpool.Pool, providers *provider.Service, vectors *vector.Client, files string, limits extract.Limits) (*Service, error) {
	queue, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return nil, fmt.Errorf("creating river insert client: %w", err)
	}
	return &Service{pool: pool, q: db.New(pool), providers: providers, vectors: vectors, queue: queue, files: files, limits: limits}, nil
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
	m, target, err := s.providers.Resolve(ctx, modelID)
	switch {
	case errors.Is(err, provider.ErrNotFound):
		fields = append(fields, FieldError{"embedding_model_id", "invalid_option", "no Model has this id"})
	case err != nil:
		return KnowledgeBase{}, err
	case m.Type != provider.TypeEmbedding:
		fields = append(fields, FieldError{"embedding_model_id", "not_applicable", fmt.Sprintf("%s is a %s Model; pick an embedding Model", m.Name, m.Type)})
	}
	if len(fields) > 0 {
		return KnowledgeBase{}, ValidationError{fields}
	}
	if err := s.nameFree(ctx, in.Name); err != nil {
		return KnowledgeBase{}, err
	}

	pctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	vecs, err := provider.Embed(pctx, target, []string{"dimension probe"})
	if err != nil {
		return KnowledgeBase{}, ErrEmbedding{fmt.Sprintf("could not embed a probe text with %s: %s", m.Name, embedReason(err)), err}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return KnowledgeBase{}, err
	}
	if err := s.vectors.CreateCollection(ctx, id, len(vecs[0])); err != nil {
		return KnowledgeBase{}, errors.Join(err, s.vectors.DropKnowledgeBase(context.WithoutCancel(ctx), id))
	}
	_, err = s.q.CreateKnowledgeBase(ctx, db.CreateKnowledgeBaseParams{
		ID: id, Name: in.Name, Description: in.Description, EmbeddingModelID: modelID, VectorSize: int32(len(vecs[0])),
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

// Update replaces the settings. The embedding Model cannot change here.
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

// ListDocuments returns up to limit Documents (clamped to 1..200) after cursor, oldest
// first, only those in status when set, and the cursor of the next page.
func (s *Service) ListDocuments(ctx context.Context, kbID uuid.UUID, status *string, cursor *uuid.UUID, limit int) ([]Document, *uuid.UUID, error) {
	if _, err := s.Get(ctx, kbID); err != nil {
		return nil, nil, err
	}
	limit = min(max(limit, 1), 200)
	rows, err := s.q.ListDocuments(ctx, db.ListDocumentsParams{KbID: kbID, Status: status, Cursor: cursor, Lim: int32(limit + 1)})
	if err != nil {
		return nil, nil, fmt.Errorf("listing documents: %w", err)
	}
	var next *uuid.UUID
	if len(rows) > limit {
		rows = rows[:limit]
		next = &rows[limit-1].ID
	}
	out := make([]Document, len(rows))
	for i, r := range rows {
		out[i] = toDocument(db.GetDocumentRow(r))
	}
	return out, next, nil
}

// CreateTextDocument stores a raw-text Document as queued and enqueues its indexing in
// the same transaction.
func (s *Service) CreateTextDocument(ctx context.Context, kbID uuid.UUID, title, text string) (Document, error) {
	title = strings.TrimSpace(title)
	var fields []FieldError
	if title == "" {
		fields = append(fields, FieldError{"title", "required", "title must not be blank"})
	}
	if strings.TrimSpace(text) == "" {
		fields = append(fields, FieldError{"text", "required", "text must not be blank"})
	}
	if len(fields) > 0 {
		return Document{}, ValidationError{fields}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Document{}, fmt.Errorf("generating the document id: %w", err)
	}
	if err := s.insertDocument(ctx, db.CreateDocumentParams{ID: id, KbID: kbID, Title: title, Text: text, ContentHash: sha256Sum(text)}, IndexDocumentArgs{id}); err != nil {
		return Document{}, err
	}
	return s.GetDocument(ctx, id)
}

// insertDocument creates a queued Document and enqueues job, its indexing or transcription,
// in one transaction. A Document with the same content in the Knowledge Base makes it
// ErrDuplicate; the unique index decides, so of two concurrent identical uploads exactly one wins.
func (s *Service) insertDocument(ctx context.Context, p db.CreateDocumentParams, job river.JobArgs) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		_, err := q.CreateDocument(ctx, p)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			existing, err := q.GetDocumentByContentHash(ctx, db.GetDocumentByContentHashParams{KbID: p.KbID, ContentHash: p.ContentHash})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("loading the duplicate: %w", err)
			}
			return ErrDuplicate{existing}
		case isViolation(err, "23503"):
			return ErrNotFound
		case err != nil:
			return fmt.Errorf("creating document: %w", err)
		}
		if _, err := s.queue.InsertTx(ctx, tx, job, nil); err != nil {
			return fmt.Errorf("enqueueing %s: %w", job.Kind(), err)
		}
		return nil
	})
}

func (s *Service) GetDocument(ctx context.Context, id uuid.UUID) (Document, error) {
	r, err := s.q.GetDocument(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	if err != nil {
		return Document{}, fmt.Errorf("loading document: %w", err)
	}
	return toDocument(r), nil
}

// ListChunks returns up to limit Chunks (clamped to 1..500) after the position cursor, in
// text order, and the cursor of the next page.
func (s *Service) ListChunks(ctx context.Context, documentID uuid.UUID, cursor *int, limit int) ([]Chunk, *int, error) {
	if _, err := s.GetDocument(ctx, documentID); err != nil {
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
		out[i] = Chunk{r.ID, int(r.Position), r.Text, int(r.TokenCount), hex.EncodeToString(r.TextHash)}
	}
	return out, next, nil
}

// rrfK damps reciprocal rank fusion: a Chunk at rank r in its Knowledge Base scores 1/(rrfK+r).
const rrfK = 60

// Retrieve returns up to topK Chunks of ready Documents most relevant to query. Each
// Knowledge Base is searched with its own embedding Model and score threshold; the
// lists are merged by rank (RRF), since scores of different Models don't compare (ADR 0004).
// Hits are checked against Postgres, so a vector whose Chunk is gone, or whose Document
// is not ready, is dropped before ranking. Each Hit keeps its own similarity score.
func (s *Service) Retrieve(ctx context.Context, kbIDs []uuid.UUID, query string, topK int) (_ []Hit, err error) {
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err() // the caller left; not a failure of ours
		}
	}()
	kbs, err := s.q.ListSearchSettings(ctx, kbIDs)
	if err != nil {
		return nil, fmt.Errorf("loading search settings: %w", err)
	}
	queryVecs := map[uuid.UUID][]float32{}  // by embedding Model: embed once per Model
	lists := make([][]vector.Hit, len(kbs)) // per Knowledge Base, best first
	var ids []uuid.UUID
	for i, kb := range kbs {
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
		if lists[i], err = s.vectors.Search(ctx, kb.ID, vec, topK*2, kb.ScoreThreshold); err != nil {
			return nil, err
		}
		for _, h := range lists[i] {
			ids = append(ids, h.ChunkID)
		}
	}

	rows, err := s.q.ListReadyChunks(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("checking hits: %w", err)
	}
	byID := make(map[uuid.UUID]db.ListReadyChunksRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	type fused struct {
		hit Hit
		rrf float64
	}
	var all []fused
	for _, list := range lists {
		rank := 0
		for _, h := range list {
			if r, ok := byID[h.ChunkID]; ok {
				rank++
				all = append(all, fused{Hit{r.ID, r.DocumentID, r.KbID, r.DocumentTitle, r.Text, h.Score, imageIDs(r.Text, r.ImageIds)}, 1 / float64(rrfK+rank)})
			}
		}
	}
	// A Chunk is in one Knowledge Base only, so its RRF is its one term; ties go to the better score.
	slices.SortStableFunc(all, func(a, b fused) int {
		return cmp.Or(cmp.Compare(b.rrf, a.rrf), cmp.Compare(b.hit.Score, a.hit.Score))
	})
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
	var kbID uuid.UUID // known once indexing started
	err := s.index(ctx, id, &kbID)
	return s.settle(ctx, id, kbID, err, lastAttempt, "indexing took too long and was stopped")
}

// TranscribeDocument is the work of a TranscribeDocumentArgs job. A failure is settled as
// IndexDocument settles one, except that running out of time is final: a recording that took
// the whole timeout would take it again.
func (s *Service) TranscribeDocument(ctx context.Context, id uuid.UUID, lastAttempt bool) error {
	var kbID uuid.UUID // known once transcription started
	err := s.transcribe(ctx, id, &kbID)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	return s.settle(ctx, id, kbID, err, lastAttempt || timedOut, "transcribing the audio did not finish in time and was stopped")
}

// settle decides what a job's err means for the Document id of Knowledge Base kbID
// (uuid.Nil when the job never started on it). timeoutReason is the job's failure reason when
// its time ran out.
func (s *Service) settle(ctx context.Context, id, kbID uuid.UUID, err error, lastAttempt bool, timeoutReason string) error {
	if err == nil {
		return nil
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
	ferr := pgx.BeginFunc(fctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.FinishIndexing(fctx, db.FinishIndexingParams{ID: id, Status: "failed", Error: &reason}); err != nil {
			return err
		}
		if err := q.DeleteDocumentImages(fctx, id); err != nil {
			return err
		}
		return q.DeleteChunksFrom(fctx, db.DeleteChunksFromParams{DocumentID: id, Position: 0})
	})
	if ferr == nil && kbID != uuid.Nil {
		ferr = s.removeImages(kbID, id)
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

// FailInterruptedWork marks failed, without Chunks, every queued, transcribing or indexing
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
	var errs []error
	for _, d := range failed {
		errs = append(errs, s.removeImages(d.KbID, d.ID))
	}
	return int64(len(failed)), errors.Join(errs...)
}

// index indexes the Document id, setting *kbID to its Knowledge Base once it has started.
func (s *Service) index(ctx context.Context, id uuid.UUID, kbID *uuid.UUID) error {
	doc, err := s.q.StartIndexing(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted since the job was enqueued
	}
	if err != nil {
		return fmt.Errorf("starting indexing: %w", err)
	}
	*kbID = doc.KbID
	m, target, err := s.providers.Resolve(ctx, doc.EmbeddingModelID)
	if err != nil {
		return fmt.Errorf("resolving the embedding model: %w", err)
	}
	text := extract.Disarm(doc.Text) // raw text or a Transcript: a typed marker is not an Image
	var images []extract.Image
	extracted := doc.FileName != nil && !provider.IsAudio(*doc.FileName)
	if extracted {
		res, err := s.extract(ctx, doc.KbID, id, *doc.FileName)
		if err != nil {
			return err
		}
		text, images = res.Text, res.Images
	}
	chunks := chunk.Split(text, int(doc.ChunkSize), int(doc.ChunkOverlap), doc.Separator)
	if len(chunks) == 0 {
		return errPermanent{"the text has nothing to index"}
	}
	// Files before rows: a row never points at a missing file, and a file left by a failure
	// is reused or removed by the next run.
	if err := s.writeImages(doc.KbID, id, images); err != nil {
		return err
	}

	vecs := make([][]float32, 0, len(chunks))
	for batch := range slices.Chunk(chunks, embedBatch) {
		inputs := make([]string, len(batch))
		for i, c := range batch {
			inputs[i] = chunk.EmbedText(c.Text)
		}
		v, err := provider.Embed(ctx, target, inputs)
		if err != nil {
			var up *provider.UpstreamError
			if errors.As(err, &up) && refused(up) {
				return errPermanent{fmt.Sprintf("embedding with %s failed: %s", m.Name, up.Error())}
			}
			return fmt.Errorf("embedding with %s: %w", m.Name, err)
		}
		vecs = append(vecs, v...)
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
			points[r.Position] = vector.Point{ChunkID: r.ID, DocumentID: id, Vector: vecs[r.Position]}
		}
		return q.DeleteChunksFrom(ctx, db.DeleteChunksFromParams{DocumentID: id, Position: int32(len(chunks))})
	})
	if isViolation(err, "23503") {
		// The Document, or its Knowledge Base, was deleted mid-way, perhaps after its files were
		// removed: take away what writeImages may have put back.
		if err := os.RemoveAll(s.documentDir(doc.KbID, id)); err != nil {
			return fmt.Errorf("removing the deleted Document's files: %w", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.dropStaleImages(doc.KbID, id, images); err != nil {
		return err
	}

	keep := make([]uuid.UUID, len(points))
	for i, pt := range points {
		keep[i] = pt.ChunkID
	}
	err = s.vectors.Upsert(ctx, doc.KbID, points)
	if err == nil {
		err = s.vectors.DeleteDocumentExcept(ctx, doc.KbID, id, keep)
	}
	if vector.IsRejected(err) {
		return errPermanent{fmt.Sprintf("storing the vectors failed: %s", err)}
	}
	if err != nil {
		return err
	}
	return s.q.FinishIndexing(ctx, db.FinishIndexingParams{ID: id, Status: "ready"})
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
	return KnowledgeBase{
		ID: r.ID, EmbeddingModelID: r.EmbeddingModelID, VectorSize: int(r.VectorSize),
		Settings: Settings{
			Name: r.Name, Description: r.Description, ChunkSize: int(r.ChunkSize), ChunkOverlap: int(r.ChunkOverlap),
			Separator: r.Separator, ScoreThreshold: r.ScoreThreshold, SpeechToTextModelID: r.SpeechToTextModelID,
		},
		DocumentCount: int(docs), Warnings: warnings(int(r.ChunkSize), maxInputTokens),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func toDocument(r db.GetDocumentRow) Document {
	return Document{
		ID: r.ID, KnowledgeBaseID: r.KbID, Title: r.Title, Status: r.Status, Error: r.Error,
		ChunkCount: int(r.ChunkCount), ContentHash: hex.EncodeToString(r.ContentHash), FileName: r.FileName, FileSize: r.FileSize,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
