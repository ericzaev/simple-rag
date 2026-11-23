package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"rag-assistant/server/internal/chunk"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/provider"
	"rag-assistant/server/internal/vector"
)

// Changing a Knowledge Base's embedding Model (ADR 0004): a ReindexArgs job builds the collection
// reindex_version with the new Model while searches keep the current one, every vector write goes
// to both (eachCollection), and a SwitchCollectionArgs job switches the alias once no indexing of
// the Knowledge Base is running or about to, then drops the old collection. A version is never
// built twice, so cleaning up after one re-index never touches the next one's collection.

// ErrReindexing means the Knowledge Base's embedding Model is being changed already.
var ErrReindexing = errors.New("the Knowledge Base's embedding Model is already being changed; wait for the re-index to finish")

// InterruptedReindexReason is the error of a re-index whose job stopped and won't resume.
const InterruptedReindexReason = "re-indexing was interrupted; change the embedding Model again"

// ReindexArgs embeds every Chunk of a Knowledge Base with the Model it is changing to, into its
// next collection. Each attempt starts over.
type ReindexArgs struct {
	KnowledgeBaseID uuid.UUID `json:"knowledge_base_id"`
	Version         int       `json:"version"` // the collection it builds; a job for another is stale
}

func (ReindexArgs) Kind() string { return "reindex_knowledge_base" }

func (ReindexArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

// SwitchCollectionArgs makes a re-indexed Knowledge Base search collection To instead of From,
// once none of its indexing is running or about to, and drops From. Re-running it is safe.
type SwitchCollectionArgs struct {
	KnowledgeBaseID uuid.UUID `json:"knowledge_base_id"`
	From            int       `json:"from"`
	To              int       `json:"to"`
}

func (SwitchCollectionArgs) Kind() string { return "switch_knowledge_base_collection" }

func (SwitchCollectionArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 5} }

// interruptedReindexAge is how long a running re-index's row must sit untouched before the
// sweep may take it for interrupted: far longer than any transaction.
const interruptedReindexAge = 10 * time.Minute

// reindexBatch is how many Chunks a re-index reads, embeds and writes at once.
const reindexBatch = 256

// ChangeEmbeddingModel learns the vector size of the Model modelID by embedding a probe text, then
// starts re-indexing the Knowledge Base with it. ErrReindexing while one runs.
func (s *Service) ChangeEmbeddingModel(ctx context.Context, kbID, modelID uuid.UUID) (KnowledgeBase, error) {
	kb, err := s.Get(ctx, kbID)
	if err != nil {
		return KnowledgeBase{}, err
	}
	if kb.EmbeddingModelID == modelID {
		return KnowledgeBase{}, ValidationError{[]FieldError{{"embedding_model_id", "unchanged", "the Knowledge Base already uses this Model"}}}
	}
	m, target, fe, err := s.embeddingModel(ctx, modelID)
	if err != nil {
		return KnowledgeBase{}, err
	}
	if fe != nil {
		return KnowledgeBase{}, ValidationError{[]FieldError{*fe}}
	}
	size, err := vectorSize(ctx, m, target)
	if err != nil {
		return KnowledgeBase{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		version, err := s.q.WithTx(tx).StartReindex(ctx, db.StartReindexParams{ID: kbID, ModelID: &modelID, VectorSize: ptr(int32(size))})
		if errors.Is(err, pgx.ErrNoRows) {
			if _, err := s.Get(ctx, kbID); err != nil {
				return err
			}
			return ErrReindexing
		}
		if err != nil {
			return fmt.Errorf("starting the re-index: %w", err)
		}
		if _, err := s.queue.InsertTx(ctx, tx, ReindexArgs{kbID, int(version)}, nil); err != nil {
			return fmt.Errorf("enqueueing the re-index: %w", err)
		}
		return nil
	})
	if err != nil {
		return KnowledgeBase{}, err
	}
	return s.Get(ctx, kbID)
}

// Reindex is the work of a ReindexArgs job. When it fails for good, or on its last attempt, the
// re-index is failed with a reason, and the Knowledge Base keeps its Model and collection.
// A job whose re-index failed meanwhile is stale: it drops what it built and stops, leaving a
// newer re-index alone.
func (s *Service) Reindex(ctx context.Context, a ReindexArgs, lastAttempt bool) error {
	kb, err := s.q.GetCollections(ctx, a.KnowledgeBaseID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.vectors.DropKnowledgeBase(ctx, a.KnowledgeBaseID) // deleted: drop what an earlier attempt built
	}
	if err != nil {
		return fmt.Errorf("loading the knowledge base: %w", err)
	}
	if kb.ReindexModelID == nil || int(kb.ReindexVersion) != a.Version {
		return s.dropStale(ctx, a.KnowledgeBaseID, a.Version)
	}
	err = s.reindex(ctx, a.KnowledgeBaseID, kb)
	return s.settleReindex(ctx, a.KnowledgeBaseID, a.Version, err, lastAttempt, "re-indexing took too long and was stopped")
}

func (s *Service) reindex(ctx context.Context, kbID uuid.UUID, kb db.GetCollectionsRow) error {
	next := vector.Collection{KB: kbID, Version: int(kb.ReindexVersion)}
	// Writes made before it exists skip it: their Chunks are in Postgres already, so the copy below gets them.
	if err := s.vectors.RecreateCollection(ctx, next, int(*kb.ReindexVectorSize)); err != nil {
		return err
	}
	fields, err := s.q.ListMetadataFields(ctx, []uuid.UUID{kbID})
	if err != nil {
		return fmt.Errorf("listing metadata fields: %w", err)
	}
	for _, f := range fields {
		if err := s.vectors.CreatePayloadIndex(ctx, next, f.Key, f.Type); err != nil {
			return err
		}
	}
	if err := s.q.SetReindexTotal(ctx, kbID); err != nil {
		return fmt.Errorf("counting chunks: %w", err)
	}
	var cursor uuid.UUID
	for {
		rows, err := s.q.ListChunksToCopy(ctx, db.ListChunksToCopyParams{KbID: kbID, Cursor: cursor, Lim: reindexBatch})
		if err != nil {
			return fmt.Errorf("listing chunks: %w", err)
		}
		if len(rows) == 0 {
			break
		}
		if err := s.copyChunks(ctx, next, *kb.ReindexModelID, rows); err != nil {
			return err
		}
		if err := s.q.AddReindexDone(ctx, db.AddReindexDoneParams{ID: kbID, N: int32(len(rows))}); err != nil {
			return fmt.Errorf("recording progress: %w", err)
		}
		cursor = rows[len(rows)-1].ID
	}
	// The switch waits for this job to finish (vectorWritesPending), so a rerun of it, which empties
	// the collection first, never races the switch.
	args := SwitchCollectionArgs{KnowledgeBaseID: kbID, From: int(kb.CollectionVersion), To: next.Version}
	if _, err := s.queue.Insert(ctx, args, nil); err != nil {
		return fmt.Errorf("enqueueing the switch: %w", err)
	}
	return nil
}

// copyChunks embeds rows with the Model modelID and writes them to col. A Chunk whose job wrote
// it to col meanwhile may now be overwritten with what rows read before it changed: those that
// changed or were deleted while this ran are written again, or deleted, so col ends up matching Postgres.
func (s *Service) copyChunks(ctx context.Context, col vector.Collection, modelID uuid.UUID, rows []db.ListChunksToCopyRow) error {
	for len(rows) > 0 {
		texts := make([]string, len(rows))
		ids := make([]uuid.UUID, len(rows))
		for i, r := range rows {
			texts[i], ids[i] = chunk.EmbedText(r.Text), r.ID
		}
		vecs, err := s.embedTexts(ctx, modelID, texts)
		if err != nil {
			return err
		}
		points := make([]vector.Point, len(rows))
		for i, r := range rows {
			var metadata map[string]any
			if err := json.Unmarshal(r.Metadata, &metadata); err != nil {
				return fmt.Errorf("decoding metadata: %w", err)
			}
			points[i] = vector.Point{ChunkID: r.ID, DocumentID: r.DocumentID, Vector: vecs[i], Metadata: metadata, Enabled: r.Enabled, Held: r.Status == "needs_metadata"}
		}
		if err := s.vectors.Upsert(ctx, col, points); err != nil {
			return err
		}
		now, err := s.q.ListChunksToCopy(ctx, db.ListChunksToCopyParams{KbID: col.KB, Ids: ids, Lim: int32(len(ids))})
		if err != nil {
			return fmt.Errorf("checking copied chunks: %w", err)
		}
		byID := map[uuid.UUID]db.ListChunksToCopyRow{}
		for _, r := range now {
			byID[r.ID] = r
		}
		var gone []uuid.UUID
		var changed []db.ListChunksToCopyRow
		for _, r := range rows {
			n, ok := byID[r.ID]
			switch {
			case !ok:
				gone = append(gone, r.ID)
			case n.Text != r.Text || !bytes.Equal(n.TextHash, r.TextHash) || n.Enabled != r.Enabled ||
				(n.Status == "needs_metadata") != (r.Status == "needs_metadata") || !bytes.Equal(n.Metadata, r.Metadata):
				changed = append(changed, n)
			}
		}
		if len(gone) > 0 {
			if err := s.vectors.Delete(ctx, col, gone); err != nil {
				return err
			}
		}
		rows = changed
	}
	return nil
}

// SwitchCollection is the work of a SwitchCollectionArgs job: it waits, snoozing, until none of
// the Knowledge Base's vector writes is running or about to, then points the alias at the new
// collection, makes its Model the Knowledge Base's and drops the old collection.
func (s *Service) SwitchCollection(ctx context.Context, a SwitchCollectionArgs, lastAttempt bool) error {
	err := s.switchCollection(ctx, a)
	if errors.As(err, new(*river.JobSnoozeError)) {
		return err
	}
	return s.settleReindex(ctx, a.KnowledgeBaseID, a.To, err, lastAttempt, "switching to the new collection took too long and was stopped")
}

func (s *Service) switchCollection(ctx context.Context, a SwitchCollectionArgs) error {
	kb, err := s.q.GetCollections(ctx, a.KnowledgeBaseID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.vectors.DropKnowledgeBase(ctx, a.KnowledgeBaseID)
	}
	if err != nil {
		return fmt.Errorf("loading the knowledge base: %w", err)
	}
	from, to := vector.Collection{KB: a.KnowledgeBaseID, Version: a.From}, vector.Collection{KB: a.KnowledgeBaseID, Version: a.To}
	switch {
	case int(kb.CollectionVersion) == a.To: // switched by an earlier run
		return s.vectors.DropCollection(ctx, from)
	case kb.ReindexModelID == nil || int(kb.ReindexVersion) != a.To: // failed meanwhile
		return s.dropStale(ctx, a.KnowledgeBaseID, a.To)
	}
	pending, err := s.vectorWritesPending(ctx, a.KnowledgeBaseID, a.To)
	if err != nil {
		return err
	}
	if pending {
		return river.JobSnooze(time.Second)
	}
	if err := s.vectors.SwitchAlias(ctx, to); err != nil {
		return err
	}
	n, err := s.q.FinishReindex(ctx, db.FinishReindexParams{ID: a.KnowledgeBaseID, Version: int32(a.To)})
	if err != nil {
		return fmt.Errorf("finishing the re-index: %w", err)
	}
	if n == 0 { // a write to the new collection failed the re-index just now: search the old one again
		return s.vectors.SwitchAlias(ctx, from)
	}
	return s.vectors.DropCollection(ctx, from)
}

// vectorWritesPending reports whether the job building version is unfinished, or a job
// that writes its vectors is running or about to. A job waiting to retry later is not waited
// for: when it runs it reads where to write then (eachCollection), so it writes the new collection,
// and waiting for its backoff could hold the switch for hours.
// River's tables are outside sqlc's schema, so this is plain SQL (ADR 0005); the CASE casts an
// argument only for the kinds that carry it.
func (s *Service) vectorWritesPending(ctx context.Context, kbID uuid.UUID, version int) (bool, error) {
	var pending bool
	err := s.pool.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM river_job j
    WHERE j.kind = $2 AND j.args->>'knowledge_base_id' = $1::uuid::text AND j.args->>'version' = $8::int::text
      AND j.state NOT IN ('completed', 'cancelled', 'discarded')
) OR EXISTS (
    SELECT 1 FROM river_job j
    WHERE j.state IN ('available', 'pending', 'running') AND CASE
        WHEN j.kind IN ($3, $4) THEN EXISTS (
            SELECT 1 FROM documents d WHERE d.id = (j.args->>'document_id')::uuid AND d.kb_id = $1::uuid)
        WHEN j.kind = $5 THEN EXISTS (
            SELECT 1 FROM chunks c JOIN documents d ON d.id = c.document_id WHERE c.id = (j.args->>'chunk_id')::uuid AND d.kb_id = $1::uuid)
        WHEN j.kind = $6 THEN j.args->>'knowledge_base_id' = $1::uuid::text
        WHEN j.kind = $7 THEN j.args->>'kb_id' = $1::uuid::text
        ELSE false END)`,
		kbID, ReindexArgs{}.Kind(), IndexDocumentArgs{}.Kind(), SyncPayloadArgs{}.Kind(), EmbedChunkArgs{}.Kind(),
		DeleteDocumentArgs{}.Kind(), CreatePayloadIndexArgs{}.Kind(), version).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("checking pending indexing: %w", err)
	}
	return pending, nil
}

// settleReindex decides what a re-index job's err means for the re-index building version, as
// settle does for a Document: a failure for good, or on the last attempt, fails the re-index. A
// Knowledge Base deleted meanwhile loses every collection a re-index built.
func (s *Service) settleReindex(ctx context.Context, kbID uuid.UUID, version int, err error, lastAttempt bool, timeoutReason string) error {
	if err == nil {
		if _, gerr := s.q.GetCollections(ctx, kbID); errors.Is(gerr, pgx.ErrNoRows) {
			return s.vectors.DropKnowledgeBase(ctx, kbID)
		}
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return river.JobSnooze(0) // shutting down: start over at the next start
	}
	var perm errPermanent
	if !errors.As(err, &perm) && !vector.IsRejected(err) && !lastAttempt {
		return err
	}
	reason := embedReason(err)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = timeoutReason
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if ferr := s.failReindex(fctx, kbID, version, reason); ferr != nil {
		return errors.Join(err, ferr)
	}
	return river.JobCancel(err)
}

// failReindex fails the re-index building version, unless it switched or failed already: the
// Knowledge Base keeps its Model, its alias goes back to its collection, and version is dropped.
func (s *Service) failReindex(ctx context.Context, kbID uuid.UUID, version int, reason string) error {
	n, err := s.q.FailReindex(ctx, db.FailReindexParams{ID: kbID, Version: int32(version), Reason: &reason})
	if err != nil {
		return fmt.Errorf("failing the re-index: %w", err)
	}
	if n == 0 { // switched, or failed by another job, which may have run before this one built version
		return s.dropStale(ctx, kbID, version)
	}
	return s.dropReindex(ctx, kbID, version)
}

// dropStale drops collection version unless it is the Knowledge Base's or the one a re-index
// builds: a failed re-index's, which a job still working on it may have created after the
// failure's cleanup. Versions are never reused, so it is garbage.
func (s *Service) dropStale(ctx context.Context, kbID uuid.UUID, version int) error {
	kb, err := s.q.GetCollections(ctx, kbID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.vectors.DropKnowledgeBase(ctx, kbID)
	}
	if err != nil {
		return fmt.Errorf("loading the knowledge base: %w", err)
	}
	if int(kb.CollectionVersion) == version || kb.ReindexModelID != nil && int(kb.ReindexVersion) == version {
		return nil
	}
	return s.vectors.DropCollection(ctx, vector.Collection{KB: kbID, Version: version})
}

// dropReindex undoes a failed re-index's collection: the alias goes back to the Knowledge Base's
// collection, for a switch cut short before its row changed, and version is dropped.
func (s *Service) dropReindex(ctx context.Context, kbID uuid.UUID, version int) error {
	kb, err := s.q.GetCollections(ctx, kbID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.vectors.DropKnowledgeBase(ctx, kbID)
	}
	if err != nil {
		return fmt.Errorf("loading the knowledge base: %w", err)
	}
	if err := s.vectors.SwitchAlias(ctx, vector.Collection{KB: kbID, Version: int(kb.CollectionVersion)}); err != nil {
		return err
	}
	return s.vectors.DropCollection(ctx, vector.Collection{KB: kbID, Version: version})
}

// failInterruptedReindexes fails every running re-index that no re-index or switch job for its
// version will finish: its job was discarded because the process died during its last attempt.
// Only rows untouched for interruptedReindexAge: one being started may hold its row locked while
// this waits, and once it commits this statement re-checks the row but not the job its snapshot
// cannot see; a running copy touches its row with every batch.
func (s *Service) failInterruptedReindexes(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
UPDATE knowledge_bases kb SET reindex_model_id = NULL, reindex_vector_size = NULL, reindex_error = $1, updated_at = now()
WHERE kb.reindex_model_id IS NOT NULL AND kb.updated_at < now() - $4::interval AND NOT EXISTS (
    SELECT 1 FROM river_job j
    WHERE j.args->>'knowledge_base_id' = kb.id::text AND j.state NOT IN ('completed', 'cancelled', 'discarded')
      AND (j.kind = $2 AND j.args->>'version' = kb.reindex_version::text OR j.kind = $3 AND j.args->>'to' = kb.reindex_version::text))
RETURNING kb.id, kb.reindex_version`, InterruptedReindexReason, ReindexArgs{}.Kind(), SwitchCollectionArgs{}.Kind(), interruptedReindexAge)
	if err != nil {
		return fmt.Errorf("failing interrupted re-indexes: %w", err)
	}
	failed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID      uuid.UUID
		Version int32
	}])
	if err != nil {
		return fmt.Errorf("failing interrupted re-indexes: %w", err)
	}
	var errs []error
	for _, f := range failed {
		errs = append(errs, s.dropReindex(ctx, f.ID, int(f.Version)))
	}
	return errors.Join(errs...)
}

// eachCollection runs write on each collection the Knowledge Base's vectors are written to, with
// the embedding Model of its vectors: its collection and, during a re-index, the one being built
// (ADR 0004). If a re-index starts, switches or ends while write runs, it runs again on the
// collections as they are then, so no write is lost to a switch. A Knowledge Base that is gone
// has nothing to write. Call it after the change being written is committed, so a re-index
// starting later copies it.
// A collection being built that is missing is skipped: the re-index creates it and then copies
// what Postgres holds, or failed and dropped it. A failure to write it that retrying won't fix,
// or on the job's last attempt, fails the re-index rather than the write: the Knowledge Base keeps
// its Model and collection, which has the write, and the Admin sees why the change failed. So a
// Document never fails for the Model it is moving to. Another failure is returned for a retry.
func (s *Service) eachCollection(ctx context.Context, kbID uuid.UUID, lastAttempt bool, write func(vector.Collection, uuid.UUID) error) error {
	kb, err := s.q.GetCollections(ctx, kbID)
	for {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("loading the knowledge base's collections: %w", err)
		}
		werr := write(vector.Collection{KB: kbID, Version: int(kb.CollectionVersion)}, kb.EmbeddingModelID)
		if werr == nil && kb.ReindexModelID != nil {
			v := int(kb.ReindexVersion)
			werr = write(vector.Collection{KB: kbID, Version: v}, *kb.ReindexModelID)
			switch {
			case werr == nil, ctx.Err() != nil: // the job stops: it is retried, or settles, as usual
			case vector.IsNotFound(werr):
				werr = nil
			case errors.As(werr, new(errPermanent)), vector.IsRejected(werr), lastAttempt:
				werr = s.failReindex(ctx, kbID, v, "writing to the new collection failed: "+embedReason(werr))
			}
		}
		var now db.GetCollectionsRow
		now, err = s.q.GetCollections(ctx, kbID)
		if err == nil && sameCollections(kb, now) {
			return werr
		}
		kb = now
	}
}

func sameCollections(a, b db.GetCollectionsRow) bool {
	return a.CollectionVersion == b.CollectionVersion && a.EmbeddingModelID == b.EmbeddingModelID && a.ReindexVersion == b.ReindexVersion &&
		(a.ReindexModelID == nil) == (b.ReindexModelID == nil)
}

// embedTexts embeds texts with the Model modelID, in batches. A refusal is errPermanent.
func (s *Service) embedTexts(ctx context.Context, modelID uuid.UUID, texts []string) ([][]float32, error) {
	m, target, err := s.providers.Resolve(ctx, modelID)
	if err != nil {
		return nil, fmt.Errorf("resolving the embedding model: %w", err)
	}
	vecs := make([][]float32, 0, len(texts))
	for i := 0; i < len(texts); i += embedBatch {
		v, err := provider.Embed(ctx, target, texts[i:min(i+embedBatch, len(texts))])
		if err != nil {
			var up *provider.UpstreamError
			if errors.As(err, &up) && refused(up) {
				return nil, errPermanent{fmt.Sprintf("embedding with %s failed: %s", m.Name, up.Error())}
			}
			return nil, fmt.Errorf("embedding with %s: %w", m.Name, err)
		}
		vecs = append(vecs, v...)
	}
	return vecs, nil
}

// embeddingModel resolves modelID, which must name an embedding Model: the FieldError says why not.
func (s *Service) embeddingModel(ctx context.Context, modelID uuid.UUID) (provider.Model, provider.Target, *FieldError, error) {
	m, target, err := s.providers.Resolve(ctx, modelID)
	switch {
	case errors.Is(err, provider.ErrNotFound):
		return m, target, &FieldError{"embedding_model_id", "invalid_option", "no Model has this id"}, nil
	case err != nil:
		return m, target, nil, err
	case m.Type != provider.TypeEmbedding:
		return m, target, &FieldError{"embedding_model_id", "not_applicable", fmt.Sprintf("%s is a %s Model; pick an embedding Model", m.Name, m.Type)}, nil
	}
	return m, target, nil, nil
}

// vectorSize learns the Model's vector size by embedding a probe text.
func vectorSize(ctx context.Context, m provider.Model, target provider.Target) (int, error) {
	pctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	vecs, err := provider.Embed(pctx, target, []string{"dimension probe"})
	if err != nil {
		return 0, ErrEmbedding{fmt.Sprintf("could not embed a probe text with %s: %s", m.Name, embedReason(err)), err}
	}
	return len(vecs[0]), nil
}

func ptr[T any](v T) *T { return &v }
