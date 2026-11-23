package knowledge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"rag-assistant/server/internal/db"
)

// ErrExternalIDTaken means the Knowledge Base already has a Document with this External ID.
// ExistingID is uuid.Nil when that Document vanished before it could be looked up.
type ErrExternalIDTaken struct{ ExistingID uuid.UUID }

func (e ErrExternalIDTaken) Error() string {
	return "the Knowledge Base already has a Document with this External ID; put a new version of it instead"
}

// Outcome is what writing a version of a Document did.
type Outcome int

const (
	Created    Outcome = iota // a new Document, queued for indexing
	Reindexing                // new content, queued for indexing again
	Updated                   // only the Metadata or the title changed: nothing is re-embedded
	Unchanged                 // nothing changed
)

// Content is a version of a Document's content: Text titled Title, or the file read from File
// and named Name.
type Content struct {
	Title, Text string
	Name        string
	File        io.Reader // nil for text
}

// DocumentOf returns the Document id; ErrNotFound when it is not one of the Knowledge Base kbID's
// (see AnyKnowledgeBase).
func (s *Service) DocumentOf(ctx context.Context, kbID, id uuid.UUID) (Document, error) {
	d, err := s.GetDocument(ctx, id)
	if err == nil && kbID != AnyKnowledgeBase && d.KnowledgeBaseID != kbID {
		return Document{}, ErrNotFound
	}
	return d, err
}

// putAttempts bounds how often PutDocument follows a Document created, or deleted, under its
// External ID by a concurrent request.
const putAttempts = 3

// ErrVersionConflict means the Document with the External ID was created or deleted by concurrent
// requests on every try: sending the version again settles it.
var ErrVersionConflict = errors.New("the Document with this External ID kept changing under concurrent requests; send the version again")

// PutDocument upserts the Knowledge Base's Document with the External ID: it creates one, or
// makes c its new version. metadata is the Document's whole Metadata and must hold every required
// value (the public API never makes a needs_metadata Document). Concurrent first puts of one
// External ID make one Document: the insert's conflict on the External ID's unique index turns
// the loser into an update, as does a Document deleted meanwhile into a create.
// An exception to the postgres skill's INSERT … ON CONFLICT DO UPDATE upsert: the version's file
// must be in its Document's folder before the transaction, so the id is looked up first.
func (s *Service) PutDocument(ctx context.Context, kbID uuid.UUID, externalID string, c Content, metadata map[string]any) (Document, Outcome, error) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	kb, err := s.Get(ctx, kbID)
	if err != nil {
		return Document{}, 0, err
	}
	fields, err := fieldsOf(ctx, s.q, kbID)
	if err != nil {
		return Document{}, 0, err
	}
	errs := append(checkExternalID(&externalID), checkContent(c, true)...)
	if _, e := checkDocumentMetadata(fields, metadata, true); len(errs)+len(e) > 0 {
		return Document{}, 0, ValidationError{append(errs, e...)}
	}
	v, err := s.stage(ctx, kb, c)
	if err != nil {
		return Document{}, 0, err
	}
	for range putAttempts {
		id, err := s.q.GetDocumentByExternalID(ctx, db.GetDocumentByExternalIDParams{KbID: kbID, ExternalID: &externalID})
		exists := err == nil
		if errors.Is(err, pgx.ErrNoRows) {
			id, err = uuid.NewV7()
		}
		if err != nil {
			return Document{}, 0, errors.Join(fmt.Errorf("loading the document by external id: %w", err), s.unstage(v))
		}
		d, out, err := s.commit(ctx, kbID, id, exists, &externalID, &v, metadata)
		if !errors.Is(err, errRaced) {
			return d, out, err
		}
	}
	return Document{}, 0, errors.Join(ErrVersionConflict, s.unstage(v))
}

// ReplaceContent makes c the content of the Knowledge Base's Document id, keeping its Metadata.
// A blank c.Title keeps the title.
func (s *Service) ReplaceContent(ctx context.Context, kbID, id uuid.UUID, c Content) (Document, Outcome, error) {
	if _, err := s.DocumentOf(ctx, kbID, id); err != nil {
		return Document{}, 0, err
	}
	kb, err := s.Get(ctx, kbID)
	if err != nil {
		return Document{}, 0, err
	}
	if errs := checkContent(c, false); len(errs) > 0 {
		return Document{}, 0, ValidationError{errs}
	}
	v, err := s.stage(ctx, kb, c)
	if err != nil {
		return Document{}, 0, err
	}
	return s.commit(ctx, kbID, id, true, nil, &v, nil)
}

// checkContent checks what the OpenAPI schema cannot see of a text version: blank text, or a
// blank title where one is needed.
func checkContent(c Content, needsTitle bool) []FieldError {
	var errs []FieldError
	if c.File != nil {
		return nil
	}
	if needsTitle && strings.TrimSpace(c.Title) == "" {
		errs = append(errs, FieldError{"title", "required", "title must not be blank"})
	}
	if strings.TrimSpace(c.Text) == "" {
		errs = append(errs, FieldError{"text", "required", "text must not be blank"})
	}
	return errs
}

// staged is a new version's content; a file's bytes are at path, first in the Knowledge Base's
// incoming folder, then in the Document's folder under a name of their own (see commit).
type staged struct {
	title, text string
	hash        []byte
	name        *string // the file's; nil for text
	size        *int64
	audio       bool
	path        string // "" for text
}

// stage reads c's file, if any, into the Knowledge Base's incoming folder, checked as an upload is.
func (s *Service) stage(ctx context.Context, kb KnowledgeBase, c Content) (staged, error) {
	if c.File == nil {
		return staged{title: strings.TrimSpace(c.Title), text: c.Text, hash: sha256Sum(c.Text)}, nil
	}
	name := strings.TrimSpace(c.Name)
	if err := checkFileName(name); err != nil {
		return staged{}, err
	}
	stt, err := s.speechModel(ctx, kb, name)
	if err != nil {
		return staged{}, err
	}
	dir := filepath.Join(s.knowledgeBaseDir(kb.ID), "incoming")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return staged{}, fmt.Errorf("storing the file: %w", err)
	}
	path := filepath.Join(dir, rand.Text())
	hash, size, err := receive(path, c.File, stt)
	if err != nil {
		return staged{}, errors.Join(err, rmMissing(path))
	}
	return staged{title: name, hash: hash, name: &name, size: &size, audio: stt != nil, path: path}, nil
}

// unstage removes a staged file that no version will use.
func (s *Service) unstage(v staged) error {
	if v.path == "" {
		return nil
	}
	return rmMissing(v.path)
}

// errRaced means another request created a Document under the External ID first.
var errRaced = errors.New("a document with this external id was created meanwhile")

// commit records v as the version of Document id: a new Document with the External ID unless
// exists, or a new version of it. v's file moves into the Document's folder first, under a name no
// other version has, which the transaction records with the version: it does no file I/O, and
// however it ends, the row names the right bytes. Afterwards a superseded version's file goes, and
// so does v's when unused. errRaced when the External ID was taken, or its Document deleted,
// meanwhile, with v's file back in incoming for the next try.
func (s *Service) commit(ctx context.Context, kbID, id uuid.UUID, exists bool, externalID *string, v *staged, metadata map[string]any) (Document, Outcome, error) {
	var original *string // v's file name in the Document's folder
	if v.path != "" {
		if err := os.MkdirAll(s.documentDir(kbID, id), 0o750); err != nil {
			return Document{}, 0, errors.Join(fmt.Errorf("storing the file: %w", err), s.unstage(*v))
		}
		name := "original-" + strings.ToLower(rand.Text())
		to := s.originalPath(kbID, id, &name)
		if err := os.Rename(v.path, to); err != nil {
			return Document{}, 0, errors.Join(fmt.Errorf("storing the file: %w", err), s.unstage(*v))
		}
		v.path, original = to, &name
	}
	var out Outcome
	var drop string // the superseded version's file
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if exists {
			var err error
			out, drop, err = s.writeVersion(ctx, tx, kbID, id, *v, original, metadata)
			if errors.Is(err, ErrNotFound) && externalID != nil {
				return errRaced // deleted since it was looked up: create it again
			}
			return err
		}
		p := db.CreateDocumentParams{
			ID: id, KbID: kbID, Title: v.title, Text: v.text, ContentHash: v.hash, FileName: v.name, FileSize: v.size,
			ExternalID: externalID, Original: original,
		}
		inserted, err := s.insertTx(ctx, tx, p, metadata, v.audio, true)
		if err == nil && !inserted {
			err = errRaced
		}
		out = Created
		return err
	})
	if errors.Is(err, errRaced) && v.path != "" { // the file goes back to wait for the next try
		back := filepath.Join(s.knowledgeBaseDir(kbID), "incoming", rand.Text())
		if rerr := os.Rename(v.path, back); rerr != nil {
			return Document{}, 0, errors.Join(fmt.Errorf("storing the file: %w", rerr), s.discard(ctx, kbID, id, *v))
		}
		v.path = back
		// Empty once the file left, unless it is a deleted Document's whose cleanup job is still to run.
		return Document{}, 0, errors.Join(err, os.Remove(s.documentDir(kbID, id)))
	}
	if errors.Is(err, errRaced) {
		return Document{}, 0, err
	}
	if isViolation(err, "23505") { // a new version's content: only the content hash's index can refuse it
		existing, lerr := s.q.GetDocumentByContentHash(ctx, db.GetDocumentByContentHashParams{KbID: kbID, ContentHash: v.hash})
		if lerr != nil && !errors.Is(lerr, pgx.ErrNoRows) {
			err = fmt.Errorf("loading the duplicate: %w", lerr)
		} else {
			err = ErrDuplicate{existing}
		}
	}
	if err != nil {
		return Document{}, 0, errors.Join(err, s.discard(ctx, kbID, id, *v))
	}
	if out == Unchanged || out == Updated {
		drop = v.path // the same bytes as the version kept, which has its own file
	}
	if drop != "" {
		if err := rmMissing(drop); err != nil {
			return Document{}, 0, err
		}
	}
	d, err := s.GetDocument(ctx, id)
	return d, out, err
}

// discard removes v's file, which no version names, and the Document's folder when no Document
// has it (commit made it, or recreated it for a Document deleted meanwhile).
func (s *Service) discard(ctx context.Context, kbID, id uuid.UUID, v staged) error {
	if v.path == "" {
		return nil
	}
	if _, err := s.q.GetDocumentPayload(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return os.RemoveAll(s.documentDir(kbID, id))
	}
	return rmMissing(v.path)
}

// writeVersion is the work of commit on an existing Document, in tx: original names v's file in
// the Document's folder (nil for text), and metadata is its whole new Metadata, or nil to keep it.
// Different content (or a failed Document) is indexed again, cancelling the previous version's
// jobs; the same content with other Metadata or title only updates those, and their payload
// without re-embedding. drop is the path of the file a new version supersedes, "" when none.
func (s *Service) writeVersion(ctx context.Context, tx pgx.Tx, kbID, id uuid.UUID, v staged, original *string, metadata map[string]any) (_ Outcome, drop string, _ error) {
	q := s.q.WithTx(tx)
	fields, err := lockedFields(ctx, q, kbID)
	if err != nil {
		return 0, "", err
	}
	cur, err := q.LockDocument(ctx, db.LockDocumentParams{ID: id, KbID: kbID})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	if err != nil {
		return 0, "", fmt.Errorf("locking the document: %w", err)
	}
	var clean map[string]any // nil keeps the Metadata
	if metadata != nil {
		var errs []FieldError
		if clean, errs = checkDocumentMetadata(fields, metadata, true); len(errs) > 0 { // under the schema lock this time
			return 0, "", ValidationError{errs}
		}
	}
	if v.title == "" {
		v.title = cur.Title
	}
	hadFile := cur.FileName != nil

	if bytes.Equal(cur.ContentHash, v.hash) && cur.Status != "failed" && hadFile == (v.name != nil) {
		var stored map[string]any
		if err := json.Unmarshal(cur.Metadata, &stored); err != nil {
			return 0, "", fmt.Errorf("decoding metadata: %w", err)
		}
		changed, err := metadataChanged(stored, clean)
		if err != nil {
			return 0, "", err
		}
		renamed := v.title != cur.Title || v.name != nil && *v.name != *cur.FileName
		if !changed && !renamed {
			return Unchanged, "", nil
		}
		if renamed { // v.name is nil exactly when cur.FileName is
			if err := q.RenameDocument(ctx, db.RenameDocumentParams{ID: id, Title: v.title, FileName: v.name}); err != nil {
				return 0, "", fmt.Errorf("renaming the document: %w", err)
			}
		}
		if changed {
			patch := map[string]any{} // a merge patch that leaves exactly clean
			for k := range stored {
				patch[k] = nil
			}
			maps.Copy(patch, clean)
			if err := s.patchMetadata(ctx, tx, kbID, []uuid.UUID{id}, patch); err != nil {
				return 0, "", err
			}
		}
		return Updated, "", nil
	}

	var meta []byte
	if clean != nil {
		if meta, err = json.Marshal(clean); err != nil {
			return 0, "", err
		}
	}
	err = q.ReplaceDocumentContent(ctx, db.ReplaceDocumentContentParams{
		ID: id, Title: v.title, Text: v.text, ContentHash: v.hash, FileName: v.name, FileSize: v.size, Original: original, Metadata: meta,
	})
	if err != nil {
		return 0, "", fmt.Errorf("storing the new version: %w", err) // a duplicate's 23505 is told apart by commit
	}
	// Indexing the new version stores its own Images, and drops the files of the old ones.
	if err := q.DeleteDocumentImages(ctx, id); err != nil {
		return 0, "", fmt.Errorf("deleting images: %w", err)
	}
	if err := s.cancelJobs(ctx, tx, id); err != nil {
		return 0, "", err
	}
	var job river.JobArgs = IndexDocumentArgs{id}
	if v.audio {
		job = TranscribeDocumentArgs{id}
	}
	if _, err := s.queue.InsertTx(ctx, tx, job, nil); err != nil {
		return 0, "", fmt.Errorf("enqueueing %s: %w", job.Kind(), err)
	}
	if hadFile {
		drop = s.originalPath(kbID, id, cur.Original)
	}
	return Reindexing, drop, nil
}

// metadataChanged reports whether clean, a checked whole Metadata (nil: kept), differs from stored.
func metadataChanged(stored, clean map[string]any) (bool, error) {
	if clean == nil {
		return false, nil
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return false, err
	}
	var next map[string]any // as stored, so types compare ([]any, not []string)
	if err := json.Unmarshal(b, &next); err != nil {
		return false, err
	}
	if stored == nil {
		stored = map[string]any{}
	}
	return !reflect.DeepEqual(stored, next), nil
}

// cancelJobs cancels, in tx, the Document's index and transcribe jobs that have not finished: a
// waiting one never runs, and a running one has its context cancelled once tx commits, so the new
// version's job is the one that indexes it. River's tables are outside sqlc's schema (ADR 0005).
func (s *Service) cancelJobs(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	rows, err := tx.Query(ctx, `
SELECT id FROM river_job
WHERE kind IN ('index_document', 'transcribe_document') AND args->>'document_id' = $1
  AND state NOT IN ('completed', 'cancelled', 'discarded')`, id.String())
	if err != nil {
		return fmt.Errorf("finding the document's jobs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("finding the document's jobs: %w", err)
	}
	for _, j := range ids {
		if _, err := s.queue.JobCancelTx(ctx, tx, j); err != nil && !errors.Is(err, river.ErrNotFound) {
			return fmt.Errorf("cancelling job %d: %w", j, err)
		}
	}
	return nil
}
