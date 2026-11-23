package knowledge

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/provider"
)

// UploadDocument stores the file read from r on the files volume, hashing it on the way,
// and creates it as a queued Document. A file's text is extracted and indexed by the index
// job; audio is first transcribed by the transcribe job, with the Knowledge Base's
// speech-to-text Model, within that Model's max file size.
// metadata is checked before r is read; without a required value a file Document is
// needs_metadata and waits (unless opts.Complete refuses it), while audio is transcribed first.
// r's errors are returned wrapped, so a size limit it enforces reaches the caller.
func (s *Service) UploadDocument(ctx context.Context, kbID uuid.UUID, name string, metadata map[string]any, r io.Reader, opts DocumentOptions) (Document, error) {
	name = strings.TrimSpace(name)
	if err := checkFileName(name); err != nil {
		return Document{}, err
	}
	kb, err := s.Get(ctx, kbID)
	if err != nil {
		return Document{}, err
	}
	fields, err := fieldsOf(ctx, s.q, kbID)
	if err != nil {
		return Document{}, err
	}
	_, errs := checkDocumentMetadata(fields, metadata, opts.Complete)
	if errs = append(checkExternalID(opts.ExternalID), errs...); len(errs) > 0 {
		return Document{}, ValidationError{errs}
	}
	stt, err := s.speechModel(ctx, kb, name)
	if err != nil {
		return Document{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Document{}, fmt.Errorf("generating the document id: %w", err)
	}
	dir := s.documentDir(kbID, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Document{}, fmt.Errorf("storing the file: %w", err)
	}
	hash, size, err := receive(filepath.Join(dir, firstOriginal), r, stt)
	if err == nil {
		p := db.CreateDocumentParams{ID: id, KbID: kbID, Title: name, ContentHash: hash, FileName: &name, FileSize: &size, ExternalID: opts.ExternalID}
		err = s.insertDocument(ctx, p, metadata, stt != nil, opts.Complete)
	}
	if err != nil {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			return Document{}, errors.Join(err, rmErr)
		}
		return Document{}, err
	}
	return s.GetDocument(ctx, id)
}

// checkFileName refuses an upload without a name or of a type that cannot be indexed.
func checkFileName(name string) error {
	switch {
	case name == "":
		return ValidationError{[]FieldError{{"file", "required", "send the file as a multipart part named file, with a filename"}}}
	case !extract.Supported(name) && !provider.IsAudio(name):
		return ValidationError{[]FieldError{{"file", "unsupported_file_type", "only .txt, .md, .html, .csv, .docx and .pdf files, and .mp3, .wav, .m4a, .ogg and .webm audio, can be uploaded"}}}
	}
	return nil
}

// speechModel returns the Knowledge Base's speech-to-text Model when the file name is audio,
// nil otherwise; audio without one is a ValidationError.
func (s *Service) speechModel(ctx context.Context, kb KnowledgeBase, name string) (*provider.Model, error) {
	if !provider.IsAudio(name) {
		return nil, nil
	}
	noModel := ValidationError{[]FieldError{{"file", "speech_to_text_model_required", "the Knowledge Base has no speech-to-text Model to transcribe audio; pick one in its settings"}}}
	if kb.SpeechToTextModelID == nil {
		return nil, noModel
	}
	stt, err := s.providers.Model(ctx, *kb.SpeechToTextModelID)
	if err != nil {
		return nil, fmt.Errorf("loading the speech-to-text model: %w", err)
	}
	if stt.Type != provider.TypeSpeechToText {
		return nil, noModel
	}
	return &stt, nil
}

// receive writes r to a new file at path and returns its sha256 and size; an empty file, or
// audio over stt's max file size, is refused (the caller removes the file).
func receive(path string, r io.Reader, stt *provider.Model) ([]byte, int64, error) {
	hash, size, err := writeFile(path, r)
	if err == nil && size == 0 {
		err = ValidationError{[]FieldError{{"file", "required", "the file is empty"}}}
	}
	// ponytail: the whole file is stored before its size is checked, so the client gets the
	// answer instead of a reset connection; cap the read at the Model's limit if disk churn matters.
	if err == nil && stt != nil && stt.MaxFileSizeBytes != nil && size > *stt.MaxFileSizeBytes {
		err = provider.FileTooLargeError{Model: stt.Name, Size: size, Limit: *stt.MaxFileSizeBytes}
	}
	return hash, size, err
}

// Original opens the uploaded file of a Document, and returns its name; ErrNotFound when the
// Document does not exist or was added as raw text. The caller closes the file.
func (s *Service) Original(ctx context.Context, id uuid.UUID) (string, *os.File, error) {
	d, err := s.q.GetDocumentOriginal(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && d.FileName == nil {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, fmt.Errorf("loading document: %w", err)
	}
	f, err := os.Open(s.originalPath(d.KbID, id, d.Original))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, ErrNotFound // lost from the volume; the Document says so when re-indexed
	}
	if err != nil {
		return "", nil, fmt.Errorf("opening the original: %w", err)
	}
	return *d.FileName, f, nil
}

// extract reads a Document's original and returns its normalized text and Images. A file
// that cannot be extracted is a permanent failure with the reason; ctx ending is not.
func (s *Service) extract(ctx context.Context, path, name string) (extract.Result, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return extract.Result{}, errPermanent{"the uploaded file is missing from the files volume; upload it again"}
	}
	if err != nil {
		return extract.Result{}, fmt.Errorf("reading the uploaded file: %w", err)
	}
	res, err := extract.Extract(ctx, name, data, s.limits)
	if err != nil && ctx.Err() != nil {
		return extract.Result{}, err // the job ran out of time or the worker is stopping
	}
	if err != nil {
		return extract.Result{}, errPermanent{"extracting the text failed: " + err.Error()}
	}
	return res, nil
}

// transcribe turns the audio Document id's original into its Transcript with the Knowledge
// Base's speech-to-text Model, normalizes it as extracted text is, stores it as the Document's
// text and enqueues the indexing, recording in on what it started on. A refusal by the provider
// and audio over the Model's limit are permanent.
func (s *Service) transcribe(ctx context.Context, id uuid.UUID, on *started) error {
	doc, err := s.q.StartTranscribing(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted, or transcribed already: a re-run or rescue of a finished job
	}
	if err != nil {
		return fmt.Errorf("starting transcription: %w", err)
	}
	*on = started{kbID: doc.KbID, hash: doc.ContentHash}
	if doc.SpeechToTextModelID == nil || doc.FileName == nil {
		return errPermanent{"the Knowledge Base has no speech-to-text Model any more; pick one in its settings and upload the audio again"}
	}
	m, target, err := s.providers.Resolve(ctx, *doc.SpeechToTextModelID)
	if err != nil {
		return fmt.Errorf("resolving the speech-to-text model: %w", err)
	}
	f, err := os.Open(s.originalPath(doc.KbID, id, doc.Original))
	if errors.Is(err, fs.ErrNotExist) {
		return errPermanent{"the uploaded file is missing from the files volume; upload it again"}
	}
	if err != nil {
		return fmt.Errorf("opening the uploaded audio: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("reading the uploaded audio's size: %w", err)
	}

	transcript, err := provider.Transcribe(ctx, target, *doc.FileName, f, st.Size())
	if err != nil {
		var tooLarge provider.FileTooLargeError
		var up *provider.UpstreamError
		switch {
		case errors.As(err, &tooLarge): // the Model's limit was lowered since the upload
			return errPermanent{tooLarge.Error()}
		case errors.As(err, &up) && refused(up):
			return errPermanent{fmt.Sprintf("transcribing with %s failed: %s", m.Name, up.Error())}
		}
		return fmt.Errorf("transcribing with %s: %w", m.Name, err)
	}
	text, err := extract.NormalizeText(transcript, s.limits.MaxText)
	if err != nil {
		return errPermanent{"normalizing the Transcript failed: " + err.Error()}
	}
	if strings.TrimSpace(text) == "" {
		return errPermanent{fmt.Sprintf("the Transcript is empty: %s recognized no speech", m.Name)}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.WithTx(tx).SetTranscript(ctx, db.SetTranscriptParams{ID: id, Text: text, ContentHash: doc.ContentHash})
		if err != nil {
			return fmt.Errorf("storing the Transcript: %w", err)
		}
		if n == 0 {
			return nil // deleted meanwhile, or replaced by a new version, which its own job transcribes
		}
		if _, err := s.queue.InsertTx(ctx, tx, IndexDocumentArgs{id}, nil); err != nil {
			return fmt.Errorf("enqueueing indexing: %w", err)
		}
		return nil
	})
}

// writeImages stores the Images of a Document that are not on the files volume yet. A file
// is named by its id, which is derived from its bytes, so one that exists is left alone:
// re-indexing rewrites nothing. Each file appears whole or not at all (written aside, then renamed).
func (s *Service) writeImages(kbID, docID uuid.UUID, images []extract.Image) error {
	if len(images) == 0 {
		return nil
	}
	dir := s.imagesDir(kbID, docID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("storing images: %w", err)
	}
	for _, img := range images {
		path := filepath.Join(dir, img.ID.String())
		if _, err := os.Stat(path); err == nil {
			continue
		}
		f, err := os.CreateTemp(dir, ".new-*")
		if err != nil {
			return fmt.Errorf("storing an image: %w", err)
		}
		_, err = f.Write(img.Data)
		if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
			err = os.Rename(f.Name(), path)
		}
		if err != nil {
			return errors.Join(fmt.Errorf("storing an image: %w", err), os.Remove(f.Name()))
		}
	}
	return nil
}

// dropStaleImages removes the image files of a Document that are not among keep: images
// a re-index no longer found, and leftovers of an interrupted write.
func (s *Service) dropStaleImages(kbID, docID uuid.UUID, keep []extract.Image) error {
	dir := s.imagesDir(kbID, docID)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing images: %w", err)
	}
	kept := map[string]bool{}
	for _, img := range keep {
		kept[img.ID.String()] = true
	}
	for _, e := range entries {
		if !kept[e.Name()] {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("removing a stale image: %w", err)
			}
		}
	}
	return nil
}

// removeImages removes the image files of a Document.
func (s *Service) removeImages(kbID, docID uuid.UUID) error {
	if err := os.RemoveAll(s.imagesDir(kbID, docID)); err != nil {
		return fmt.Errorf("removing images: %w", err)
	}
	return nil
}

// ImageFile is an Image's file, open for reading; the caller closes File.
type ImageFile struct {
	ID       uuid.UUID
	MIME     string
	Modified time.Time
	File     *os.File
}

// Image opens the Image id if it belongs to a ready Document of one of kbIDs, or of any
// Knowledge Base when kbIDs is nil; anything else is ErrNotFound. The same image in several Documents
// is one id, and any of its copies will do.
func (s *Service) Image(ctx context.Context, id uuid.UUID, kbIDs []uuid.UUID) (ImageFile, error) {
	if kbIDs != nil && len(kbIDs) == 0 {
		return ImageFile{}, ErrNotFound
	}
	r, err := s.q.GetImage(ctx, db.GetImageParams{ID: id, KbIds: kbIDs})
	if errors.Is(err, pgx.ErrNoRows) {
		return ImageFile{}, ErrNotFound
	}
	if err != nil {
		return ImageFile{}, fmt.Errorf("loading image: %w", err)
	}
	f, err := os.Open(filepath.Join(s.imagesDir(r.KbID, r.DocumentID), id.String()))
	if errors.Is(err, fs.ErrNotExist) {
		return ImageFile{}, ErrNotFound // lost from the volume; a re-index writes it again
	}
	if err != nil {
		return ImageFile{}, fmt.Errorf("opening image: %w", err)
	}
	return ImageFile{ID: id, MIME: r.Mime, Modified: r.CreatedAt, File: f}, nil
}

// knowledgeBaseDir holds everything a Knowledge Base keeps on the files volume (ADR 0007 layout).
func (s *Service) knowledgeBaseDir(kbID uuid.UUID) string {
	return filepath.Join(s.files, "kb", kbID.String())
}

// documentDir holds a Document's original and its images.
func (s *Service) documentDir(kbID, id uuid.UUID) string {
	return filepath.Join(s.knowledgeBaseDir(kbID), "docs", id.String())
}

// firstOriginal is the file name of a Document's first upload. A later version's file gets a name
// of its own, recorded with the version (documents.original): it is never another's.
const firstOriginal = "original"

// originalPath is the Document's file named original, or the first upload's when nil.
func (s *Service) originalPath(kbID, id uuid.UUID, original *string) string {
	name := firstOriginal
	if original != nil {
		name = *original
	}
	return filepath.Join(s.documentDir(kbID, id), name)
}

// rmMissing removes path; one that is not there is fine.
func rmMissing(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", filepath.Base(path), err)
	}
	return nil
}

func (s *Service) imagesDir(kbID, id uuid.UUID) string {
	return filepath.Join(s.documentDir(kbID, id), "images")
}

// ErrUploadInterrupted means reading the uploaded file failed: the client left or its body
// was cut off or over a limit. The underlying error stays wrapped.
var ErrUploadInterrupted = errors.New("the upload ended before the whole file arrived")

// bodyReader remembers a read failure, to tell the client's failures from the disk's.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// writeFile copies r to a new file at path, synced to disk, and returns its sha256 and size.
func writeFile(path string, r io.Reader) ([]byte, int64, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return nil, 0, fmt.Errorf("storing the file: %w", err)
	}
	h := sha256.New()
	br := &bodyReader{r: r}
	n, err := io.Copy(io.MultiWriter(f, h), br)
	if err != nil {
		f.Close()
		if br.err != nil { // the client side: a cut-off body, or the size limit
			return nil, 0, fmt.Errorf("%w: %w", ErrUploadInterrupted, br.err)
		}
		return nil, 0, fmt.Errorf("storing the file: %w", err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return nil, 0, fmt.Errorf("storing the file: %w", err)
	}
	return h.Sum(nil), n, nil
}
