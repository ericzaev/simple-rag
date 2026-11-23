package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"rag-assistant/server/internal/chunk"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/vector"
)

// DeleteDocumentArgs removes a deleted Document's vectors, original file and Image files.
// Re-running it is safe.
type DeleteDocumentArgs struct {
	KnowledgeBaseID uuid.UUID `json:"knowledge_base_id"`
	DocumentID      uuid.UUID `json:"document_id"`
}

func (DeleteDocumentArgs) Kind() string { return "delete_document" }

// EmbedChunkArgs re-embeds an edited Chunk. It reads the Chunk when it runs, so re-running it is safe.
type EmbedChunkArgs struct {
	ChunkID uuid.UUID `json:"chunk_id"`
}

func (EmbedChunkArgs) Kind() string { return "embed_chunk" }

// ErrNotIndexed means the Document is not indexed (ready or needs_metadata, enabled or not), so its
// Chunks cannot be edited: indexing is on its way and would rewrite them, or it failed and a retry may.
var ErrNotIndexed = errors.New("the Document's Chunks can be edited only once it is indexed; wait for indexing to finish")

// UpdateDocument merge-patches the Document's Metadata, as UpdateMetadata does (nil leaves it),
// and sets whether it is enabled (nil leaves it), in one transaction. Its vectors' payload follows
// in a job, without re-embedding. kbID: see AnyKnowledgeBase. With opts.Complete, a patch may
// not leave a required field without a value.
func (s *Service) UpdateDocument(ctx context.Context, kbID, id uuid.UUID, patch map[string]any, enabled *bool, opts DocumentOptions) (Document, error) {
	d, err := s.DocumentOf(ctx, kbID, id)
	if err != nil {
		return Document{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if patch != nil {
			err := s.patchMetadata(ctx, tx, d.KnowledgeBaseID, []uuid.UUID{id}, patch)
			if errors.As(err, new(ErrNotInKnowledgeBase)) {
				return ErrNotFound // deleted meanwhile
			}
			if err != nil {
				return err
			}
			if opts.Complete {
				if err := checkComplete(ctx, s.q.WithTx(tx), d.KnowledgeBaseID, id); err != nil {
					return err
				}
			}
		}
		if enabled == nil {
			return nil
		}
		n, err := s.q.WithTx(tx).SetDocumentEnabled(ctx, db.SetDocumentEnabledParams{ID: id, Enabled: *enabled})
		if err != nil {
			return fmt.Errorf("setting enabled: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return s.enqueue(ctx, tx, []uuid.UUID{id}, nil)
	})
	if err != nil {
		return Document{}, err
	}
	return s.GetDocument(ctx, id)
}

// checkComplete returns a ValidationError naming each required field the Document has no value for.
func checkComplete(ctx context.Context, q *db.Queries, kbID, id uuid.UUID) error {
	p, err := q.GetDocumentPayload(ctx, id)
	if err != nil {
		return fmt.Errorf("loading metadata: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(p.Metadata, &m); err != nil {
		return fmt.Errorf("decoding metadata: %w", err)
	}
	fields, err := fieldsOf(ctx, q, kbID)
	if err != nil {
		return err
	}
	if errs := missingRequired(fields, m, nil); len(errs) > 0 {
		return ValidationError{errs}
	}
	return nil
}

// DeleteDocument deletes the Document with its Chunks and Image rows at once, and enqueues
// removing its vectors and files, so a Qdrant outage neither blocks it nor orphans anything.
// kbID: see AnyKnowledgeBase.
func (s *Service) DeleteDocument(ctx context.Context, kbID, id uuid.UUID) error {
	var only *uuid.UUID
	if kbID != AnyKnowledgeBase {
		only = &kbID
	}
	return s.deleteDocument(ctx, func(q *db.Queries) (db.DeleteDocumentRow, error) {
		return q.DeleteDocument(ctx, db.DeleteDocumentParams{ID: id, KbID: only})
	})
}

// DeleteByExternalID deletes the Knowledge Base's Document with the External ID, as DeleteDocument does.
func (s *Service) DeleteByExternalID(ctx context.Context, kbID uuid.UUID, externalID string) error {
	return s.deleteDocument(ctx, func(q *db.Queries) (db.DeleteDocumentRow, error) {
		r, err := q.DeleteDocumentByExternalID(ctx, db.DeleteDocumentByExternalIDParams{KbID: kbID, ExternalID: &externalID})
		return db.DeleteDocumentRow(r), err
	})
}

// deleteDocument runs del, which deletes one Document, and enqueues its cleanup in the same transaction.
func (s *Service) deleteDocument(ctx context.Context, del func(*db.Queries) (db.DeleteDocumentRow, error)) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		d, err := del(s.q.WithTx(tx))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("deleting document: %w", err)
		}
		if _, err := s.queue.InsertTx(ctx, tx, DeleteDocumentArgs{d.KbID, d.ID}, nil); err != nil {
			return fmt.Errorf("enqueueing the document's cleanup: %w", err)
		}
		return nil
	})
}

// RemoveDocument is the work of a DeleteDocumentArgs job: it removes a deleted Document's files
// (the original and its Images) and its vectors. lastAttempt: see eachCollection.
func (s *Service) RemoveDocument(ctx context.Context, kbID, id uuid.UUID, lastAttempt bool) error {
	if err := os.RemoveAll(s.documentDir(kbID, id)); err != nil {
		return fmt.Errorf("removing the document's files: %w", err)
	}
	return s.eachCollection(ctx, kbID, lastAttempt, func(col vector.Collection, _ uuid.UUID) error {
		return s.vectors.DeleteDocumentExcept(ctx, col, id, nil)
	})
}

// UpdateChunk sets the Chunk's text (nil leaves it) and whether it is enabled (nil leaves it), and
// enqueues re-embedding it, or only a payload sync when the text stays. Every Image marker left in
// the text must name one of the Document's Images (ADR 0007), and the text must fit the embedding
// Model's input. ErrNotIndexed unless the Document is indexed.
func (s *Service) UpdateChunk(ctx context.Context, documentID, chunkID uuid.UUID, text *string, enabled *bool) (Chunk, error) {
	var out Chunk
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		d, err := q.LockChunkDocument(ctx, db.LockChunkDocumentParams{ChunkID: chunkID, DocumentID: documentID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("locking the chunk's document: %w", err)
		}
		if d.Status != "ready" && d.Status != "needs_metadata" {
			return ErrNotIndexed
		}
		p := db.UpdateChunkParams{ID: chunkID, Enabled: enabled}
		var job river.JobArgs = SyncPayloadArgs{documentID}
		if text != nil {
			images, err := q.ListDocumentImageIDs(ctx, documentID)
			if err != nil {
				return fmt.Errorf("loading the document's images: %w", err)
			}
			t := strings.TrimSpace(*text)
			// ponytail: without the Model's max input, twice the chunk size; the estimate errs high.
			limit := 2 * int(d.ChunkSize)
			if d.MaxInputTokens != nil {
				limit = int(*d.MaxInputTokens)
			}
			if fe := checkChunkText(t, images, limit); fe != nil {
				return ValidationError{[]FieldError{*fe}}
			}
			tokens := int32(chunk.Tokens(t))
			p.Text, p.TextHash, p.TokenCount = &t, chunk.Hash(t), &tokens
			job = EmbedChunkArgs{chunkID}
		}
		r, err := q.UpdateChunk(ctx, p)
		if err != nil {
			return fmt.Errorf("updating chunk: %w", err)
		}
		out = toChunk(db.ListChunksRow(r))
		if _, err := s.queue.InsertTx(ctx, tx, job, nil); err != nil {
			return fmt.Errorf("enqueueing %s: %w", job.Kind(), err)
		}
		return nil
	})
	return out, err
}

// checkChunkText checks an edited Chunk's text: it has something to embed, within limit tokens,
// and each of its Image markers names one of the Document's images.
func checkChunkText(text string, images []uuid.UUID, limit int) *FieldError {
	if strings.TrimSpace(chunk.EmbedText(text)) == "" {
		return &FieldError{"text", "required", "text must have more than Image markers"}
	}
	if n := chunk.Tokens(text); n > limit {
		return &FieldError{"text", "too_long", fmt.Sprintf("text is about %d tokens, over the limit of %d the embedding Model can take", n, limit)}
	}
	for _, id := range extract.ImageIDs(text) {
		if !slices.Contains(images, id) {
			return &FieldError{"text", "unknown_image", fmt.Sprintf("%s is not an Image of this Document; keep only its own markers", extract.MarkerOf(id))}
		}
	}
	return nil
}

// EmbedChunk is the work of an EmbedChunkArgs job: it embeds the Chunk's text as it is now and
// writes its vector with its payload. If the Chunk, or its Document's payload, changed while that
// ran, it is done again, and if the Chunk was deleted its vector is removed: whichever job writes
// last, the vector ends up matching Postgres.
func (s *Service) EmbedChunk(ctx context.Context, id uuid.UUID, lastAttempt bool) error {
	c, err := s.q.GetChunkPayload(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted; whoever deleted it removes its vector
	}
	if err != nil {
		return fmt.Errorf("loading chunk: %w", err)
	}
	for {
		var metadata map[string]any
		if err := json.Unmarshal(c.Metadata, &metadata); err != nil {
			return fmt.Errorf("decoding metadata: %w", err)
		}
		err := s.eachCollection(ctx, c.KbID, lastAttempt, func(col vector.Collection, modelID uuid.UUID) error {
			vecs, err := s.embedTexts(ctx, modelID, []string{chunk.EmbedText(c.Text)})
			if err != nil {
				return err
			}
			return s.vectors.Upsert(ctx, col, []vector.Point{{
				ChunkID: id, DocumentID: c.DocumentID, Vector: vecs[0], Metadata: metadata,
				Enabled: c.Enabled, Held: c.Status == "needs_metadata",
			}})
		})
		if errors.As(err, new(errPermanent)) {
			// ponytail: the Chunk keeps its old vector; flag the Chunk if Admins need to see this.
			return river.JobCancel(err)
		}
		if err != nil {
			return err
		}
		now, err := s.q.GetChunkPayload(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) { // deleted meanwhile, perhaps before its cleanup ran
			return s.eachCollection(ctx, c.KbID, lastAttempt, func(col vector.Collection, _ uuid.UUID) error {
				return s.vectors.Delete(ctx, col, []uuid.UUID{id})
			})
		}
		if err != nil {
			return fmt.Errorf("loading chunk: %w", err)
		}
		if samePayload(c, now) {
			return nil
		}
		c = now
	}
}

func samePayload(a, b db.GetChunkPayloadRow) bool {
	return bytes.Equal(a.TextHash, b.TextHash) && a.Text == b.Text && a.Enabled == b.Enabled &&
		(a.Status == "needs_metadata") == (b.Status == "needs_metadata") && bytes.Equal(a.Metadata, b.Metadata)
}

// reconcileBatch is how many vector ids the reconcile checks against Postgres at once.
const reconcileBatch = 1000

// ReconcileVectors deletes every vector, in every Knowledge Base, whose Chunk is no longer in
// Postgres, and returns how many it deleted. A Chunk's row is always written before its vector,
// so a vector without one is an orphan: of a Document deleted or failed while its vectors were
// being written, or left behind by a crash or an outage.
func (s *Service) ReconcileVectors(ctx context.Context) (int, error) {
	kbs, err := s.q.ListKnowledgeBases(ctx)
	if err != nil {
		return 0, fmt.Errorf("listing knowledge bases: %w", err)
	}
	deleted := 0
	for _, kb := range kbs {
		var offset *uuid.UUID
		for {
			ids, next, err := s.vectors.IDs(ctx, kb.KnowledgeBase.ID, offset, reconcileBatch)
			if err != nil {
				return deleted, err
			}
			existing, err := s.q.ListExistingChunkIDs(ctx, ids)
			if err != nil {
				return deleted, fmt.Errorf("checking chunk ids: %w", err)
			}
			orphans := slices.DeleteFunc(ids, func(id uuid.UUID) bool { return slices.Contains(existing, id) })
			if len(orphans) > 0 {
				err := s.eachCollection(ctx, kb.KnowledgeBase.ID, false, func(col vector.Collection, _ uuid.UUID) error {
					return s.vectors.Delete(ctx, col, orphans)
				})
				if err != nil {
					return deleted, err
				}
				deleted += len(orphans)
			}
			if next == nil {
				break
			}
			offset = next
		}
	}
	return deleted, nil
}
