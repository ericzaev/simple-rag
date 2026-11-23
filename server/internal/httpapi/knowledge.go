package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"

	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

func (s *server) ListAllModels(ctx context.Context, req ListAllModelsRequestObject) (ListAllModelsResponseObject, error) {
	ms, err := s.providers.ListAllModels(ctx, (*provider.ModelType)(req.Params.Type))
	if err != nil {
		return nil, err
	}
	out := ModelList{Items: make([]Model, len(ms))}
	for i, m := range ms {
		out.Items[i] = toModel(m)
	}
	return ListAllModels200JSONResponse(out), nil
}

func (s *server) ListKnowledgeBases(ctx context.Context, _ ListKnowledgeBasesRequestObject) (ListKnowledgeBasesResponseObject, error) {
	kbs, err := s.knowledge.List(ctx)
	if err != nil {
		return nil, err
	}
	out := KnowledgeBaseList{Items: make([]KnowledgeBase, len(kbs))}
	for i, kb := range kbs {
		out.Items[i] = toKnowledgeBase(kb)
	}
	return ListKnowledgeBases200JSONResponse(out), nil
}

func (s *server) CreateKnowledgeBase(ctx context.Context, req CreateKnowledgeBaseRequestObject) (CreateKnowledgeBaseResponseObject, error) {
	b := req.Body
	kb, err := s.knowledge.Create(ctx, b.EmbeddingModelId, knowledge.Settings{
		Name: b.Name, Description: deref(b.Description), ChunkSize: b.ChunkSize, ChunkOverlap: b.ChunkOverlap,
		Separator: string(b.Separator), ScoreThreshold: b.ScoreThreshold, SpeechToTextModelID: b.SpeechToTextModelId,
	})
	if err != nil {
		return nil, err
	}
	return CreateKnowledgeBase201JSONResponse(toKnowledgeBase(kb)), nil
}

func (s *server) GetKnowledgeBase(ctx context.Context, req GetKnowledgeBaseRequestObject) (GetKnowledgeBaseResponseObject, error) {
	kb, err := s.knowledge.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return GetKnowledgeBase200JSONResponse(toKnowledgeBase(kb)), nil
}

func (s *server) UpdateKnowledgeBase(ctx context.Context, req UpdateKnowledgeBaseRequestObject) (UpdateKnowledgeBaseResponseObject, error) {
	b := req.Body
	kb, err := s.knowledge.Update(ctx, req.Id, knowledge.Settings{
		Name: b.Name, Description: deref(b.Description), ChunkSize: b.ChunkSize, ChunkOverlap: b.ChunkOverlap,
		Separator: string(b.Separator), ScoreThreshold: b.ScoreThreshold, SpeechToTextModelID: b.SpeechToTextModelId,
	})
	if err != nil {
		return nil, err
	}
	return UpdateKnowledgeBase200JSONResponse(toKnowledgeBase(kb)), nil
}

func (s *server) DeleteKnowledgeBase(ctx context.Context, req DeleteKnowledgeBaseRequestObject) (DeleteKnowledgeBaseResponseObject, error) {
	if err := s.knowledge.Delete(ctx, req.Id); err != nil {
		return nil, err
	}
	return DeleteKnowledgeBase204Response{}, nil
}

func (s *server) ListDocuments(ctx context.Context, req ListDocumentsRequestObject) (ListDocumentsResponseObject, error) {
	limit := 50
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	docs, next, err := s.knowledge.ListDocuments(ctx, req.Id, (*string)(req.Params.Status), req.Params.Cursor, limit)
	if err != nil {
		return nil, err
	}
	page := DocumentPage{Items: make([]Document, len(docs)), NextCursor: next}
	for i, d := range docs {
		page.Items[i] = toDocument(d)
	}
	return ListDocuments200JSONResponse(page), nil
}

func (s *server) CreateTextDocument(ctx context.Context, req CreateTextDocumentRequestObject) (CreateTextDocumentResponseObject, error) {
	d, err := s.knowledge.CreateTextDocument(ctx, req.Id, req.Body.Title, req.Body.Text)
	if err != nil {
		return nil, err
	}
	return CreateTextDocument202JSONResponse(toDocument(d)), nil
}

// UploadDocument takes the one part named file; see the operation in api/openapi.yaml.
func (s *server) UploadDocument(ctx context.Context, req UploadDocumentRequestObject) (UploadDocumentResponseObject, error) {
	defer drainBody(ctx)
	name, file, err := s.filePart(req.Body)
	if err != nil {
		return nil, err
	}
	d, err := s.knowledge.UploadDocument(ctx, req.Id, name, file)
	if err != nil {
		return nil, err
	}
	return UploadDocument202JSONResponse(toDocument(d)), nil
}

// drainBody reads what is left of an upload's body, up to its limit, before the answer is
// written: a refusal sent while the client is still uploading ends in a reset connection
// instead of the error. Defer it first thing in an upload handler.
func drainBody(ctx context.Context) {
	if r, ok := ctx.Value(requestKey{}).(*http.Request); ok {
		_, _ = io.Copy(io.Discard, r.Body)
	}
}

// filePart reads up to the one multipart part named file, an upload, and returns its
// filename and its bytes capped at the upload limit.
func (s *server) filePart(mr *multipart.Reader) (string, io.Reader, error) {
	p, err := mr.NextPart()
	if errors.Is(err, io.EOF) {
		return "", nil, fieldErrors{{Field: "file", Code: "required", Message: "send the file as a multipart part named file"}}
	}
	if err != nil {
		return "", nil, requestError(err)
	}
	if p.FormName() != "file" {
		return "", nil, fieldErrors{{Field: p.FormName(), Code: "unknown_field", Message: "the only part is file"}}
	}
	return p.FileName(), http.MaxBytesReader(nil, p, s.maxUpload), nil
}

func (s *server) DownloadDocumentFile(ctx context.Context, req DownloadDocumentFileRequestObject) (DownloadDocumentFileResponseObject, error) {
	name, f, err := s.knowledge.Original(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	r, ok := ctx.Value(requestKey{}).(*http.Request)
	if !ok {
		f.Close()
		return nil, errors.New("the withRequest middleware is missing")
	}
	return original{r, name, f}, nil
}

// original serves an uploaded file with http.ServeContent, so Range and conditional
// requests work. It is always an attachment and never sniffed, so an uploaded html file
// cannot run as a page on this origin.
type original struct {
	r    *http.Request
	name string
	f    *os.File
}

func (o original) VisitDownloadDocumentFileResponse(w http.ResponseWriter) error {
	defer o.f.Close()
	st, err := o.f.Stat()
	if err != nil {
		return fmt.Errorf("reading the original's modification time: %w", err)
	}
	h := w.Header()
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": o.name})
	if cd == "" { // a name that cannot be encoded
		cd = "attachment"
	}
	h.Set("Content-Disposition", cd)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	http.ServeContent(w, o.r, o.name, st.ModTime(), o.f)
	return nil
}

func (s *server) GetDocument(ctx context.Context, req GetDocumentRequestObject) (GetDocumentResponseObject, error) {
	d, err := s.knowledge.GetDocument(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return GetDocument200JSONResponse(toDocument(d)), nil
}

func (s *server) ListChunks(ctx context.Context, req ListChunksRequestObject) (ListChunksResponseObject, error) {
	limit := 100
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	cs, next, err := s.knowledge.ListChunks(ctx, req.Id, req.Params.Cursor, limit)
	if err != nil {
		return nil, err
	}
	page := ChunkPage{Items: make([]Chunk, len(cs)), NextCursor: next}
	for i, c := range cs {
		page.Items[i] = Chunk{Id: c.ID, Position: c.Position, Text: c.Text, TokenCount: c.TokenCount, TextHash: c.TextHash}
	}
	return ListChunks200JSONResponse(page), nil
}

func toKnowledgeBase(kb knowledge.KnowledgeBase) KnowledgeBase {
	ws := make([]Warning, len(kb.Warnings))
	for i, w := range kb.Warnings {
		ws[i] = Warning{Code: w.Code, Field: w.Field, Message: w.Message}
	}
	return KnowledgeBase{
		Id: kb.ID, Name: kb.Name, Description: kb.Description, EmbeddingModelId: kb.EmbeddingModelID, SpeechToTextModelId: kb.SpeechToTextModelID, VectorSize: kb.VectorSize,
		ChunkSize: kb.ChunkSize, ChunkOverlap: kb.ChunkOverlap, Separator: Separator(kb.Separator), ScoreThreshold: kb.ScoreThreshold,
		DocumentCount: kb.DocumentCount, Warnings: ws, CreatedAt: kb.CreatedAt, UpdatedAt: kb.UpdatedAt,
	}
}

func toDocument(d knowledge.Document) Document {
	return Document{
		Id: d.ID, KnowledgeBaseId: d.KnowledgeBaseID, Title: d.Title, Status: DocumentStatus(d.Status), Error: d.Error,
		ChunkCount: d.ChunkCount, ContentHash: d.ContentHash, FileName: d.FileName, FileSize: d.FileSize,
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

func (s *server) GetImage(ctx context.Context, req GetImageRequestObject) (GetImageResponseObject, error) {
	img, err := s.chat.Image(ctx, currentUser(ctx), req.Id)
	if err != nil {
		return nil, err
	}
	r, ok := ctx.Value(requestKey{}).(*http.Request)
	if !ok {
		img.File.Close()
		return nil, errors.New("the withRequest middleware is missing")
	}
	return imageFile{r, img}, nil
}

// imageFile serves an Image inline with http.ServeContent, under the type it was sniffed as
// when extracted (one browsers show as an image, never html or svg) and never re-sniffed.
// The browser revalidates every time, so access is checked on every use.
type imageFile struct {
	r   *http.Request
	img knowledge.ImageFile
}

func (i imageFile) VisitGetImageResponse(w http.ResponseWriter) error {
	defer i.img.File.Close()
	h := w.Header()
	h.Set("Content-Type", i.img.MIME)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+i.img.ID.String()+`"`) // the id is derived from the bytes
	http.ServeContent(w, i.r, "", i.img.Modified, i.img.File)
	return nil
}
