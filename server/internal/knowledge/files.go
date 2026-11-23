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

	"github.com/google/uuid"

	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/extract"
)

// UploadDocument stores the file read from r on the files volume, hashing it on the way,
// and creates it as a queued Document whose text is extracted and indexed by the index job.
// r's errors are returned wrapped, so a size limit it enforces reaches the caller.
func (s *Service) UploadDocument(ctx context.Context, kbID uuid.UUID, name string, r io.Reader) (Document, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return Document{}, ValidationError{[]FieldError{{"file", "required", "send the file as a multipart part named file, with a filename"}}}
	case !extract.Supported(name):
		return Document{}, ValidationError{[]FieldError{{"file", "unsupported_file_type", "only .txt, .md, .html, .csv, .docx and .pdf files can be uploaded"}}}
	}
	if _, err := s.Get(ctx, kbID); err != nil {
		return Document{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Document{}, fmt.Errorf("generating the document id: %w", err)
	}
	dir := filepath.Dir(s.originalPath(kbID, id))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Document{}, fmt.Errorf("storing the file: %w", err)
	}
	hash, size, err := writeFile(s.originalPath(kbID, id), r)
	if err == nil && size == 0 {
		err = ValidationError{[]FieldError{{"file", "required", "the file is empty"}}}
	}
	if err == nil {
		err = s.insertDocument(ctx, db.CreateDocumentParams{ID: id, KbID: kbID, Title: name, ContentHash: hash, FileName: &name, FileSize: &size})
	}
	if err != nil {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			return Document{}, errors.Join(err, rmErr)
		}
		return Document{}, err
	}
	return s.GetDocument(ctx, id)
}

// Original opens the uploaded file of a Document, and returns its name; ErrNotFound when the
// Document does not exist or was added as raw text. The caller closes the file.
func (s *Service) Original(ctx context.Context, id uuid.UUID) (string, *os.File, error) {
	d, err := s.GetDocument(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if d.FileName == nil {
		return "", nil, ErrNotFound
	}
	f, err := os.Open(s.originalPath(d.KnowledgeBaseID, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, ErrNotFound // lost from the volume; the Document says so when re-indexed
	}
	if err != nil {
		return "", nil, fmt.Errorf("opening the original: %w", err)
	}
	return *d.FileName, f, nil
}

// extract reads a Document's original and returns its normalized text. A file that cannot
// be extracted is a permanent failure with the reason; ctx ending is not.
func (s *Service) extract(ctx context.Context, kbID, id uuid.UUID, name string) (string, error) {
	data, err := os.ReadFile(s.originalPath(kbID, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", errPermanent{"the uploaded file is missing from the files volume; upload it again"}
	}
	if err != nil {
		return "", fmt.Errorf("reading the uploaded file: %w", err)
	}
	res, err := extract.Extract(ctx, name, data, s.limits)
	if err != nil && ctx.Err() != nil {
		return "", err // the job ran out of time or the worker is stopping
	}
	if err != nil {
		return "", errPermanent{"extracting the text failed: " + err.Error()}
	}
	return res.Text, nil
}

// knowledgeBaseDir holds everything a Knowledge Base keeps on the files volume (ADR 0007 layout).
func (s *Service) knowledgeBaseDir(kbID uuid.UUID) string {
	return filepath.Join(s.files, "kb", kbID.String())
}

func (s *Service) originalPath(kbID, id uuid.UUID) string {
	return filepath.Join(s.knowledgeBaseDir(kbID), "docs", id.String(), "original")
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
