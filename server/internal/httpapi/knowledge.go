package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"

	"github.com/google/uuid"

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

func (s *server) ChangeEmbeddingModel(ctx context.Context, req ChangeEmbeddingModelRequestObject) (ChangeEmbeddingModelResponseObject, error) {
	kb, err := s.knowledge.ChangeEmbeddingModel(ctx, req.Id, req.Body.EmbeddingModelId)
	if err != nil {
		return nil, err
	}
	return ChangeEmbeddingModel202JSONResponse(toKnowledgeBase(kb)), nil
}

func (s *server) DeleteKnowledgeBase(ctx context.Context, req DeleteKnowledgeBaseRequestObject) (DeleteKnowledgeBaseResponseObject, error) {
	if err := s.knowledge.Delete(ctx, req.Id); err != nil {
		return nil, err
	}
	return DeleteKnowledgeBase204Response{}, nil
}

func (s *server) ListDocuments(ctx context.Context, req ListDocumentsRequestObject) (ListDocumentsResponseObject, error) {
	page, err := s.documentPage(ctx, req.Id, req.Params)
	if err != nil {
		return nil, err
	}
	return ListDocuments200JSONResponse(page), nil
}

// documentPage lists a Knowledge Base's Documents, for the internal and the public API.
func (s *server) documentPage(ctx context.Context, kbID uuid.UUID, p ListDocumentsParams) (DocumentPage, error) {
	limit := 50
	if p.Limit != nil {
		limit = *p.Limit
	}
	docs, next, err := s.knowledge.ListDocuments(ctx, kbID, knowledge.DocumentQuery{
		Status: (*string)(p.Status), Filters: deref(p.Filter), Search: deref(p.Q),
		TimeZone: deref(p.Tz), Cursor: p.Cursor, Limit: limit,
	})
	if err != nil {
		return DocumentPage{}, err
	}
	page := DocumentPage{Items: make([]Document, len(docs)), NextCursor: next}
	for i, d := range docs {
		page.Items[i] = toDocument(d)
	}
	return page, nil
}

func (s *server) CreateTextDocument(ctx context.Context, req CreateTextDocumentRequestObject) (CreateTextDocumentResponseObject, error) {
	d, err := s.knowledge.CreateTextDocument(ctx, req.Id, req.Body.Title, req.Body.Text, deref(req.Body.Metadata), knowledge.DocumentOptions{})
	if err != nil {
		return nil, err
	}
	return CreateTextDocument202JSONResponse(toDocument(d)), nil
}

// UploadDocument takes an optional metadata part, then the part named file; see the operation
// in api/openapi.yaml.
func (s *server) UploadDocument(ctx context.Context, req UploadDocumentRequestObject) (UploadDocumentResponseObject, error) {
	defer drainBody(ctx)
	up, err := s.uploadParts(req.Body, false)
	if err != nil {
		return nil, err
	}
	d, err := s.knowledge.UploadDocument(ctx, req.Id, up.name, up.metadata, up.file, knowledge.DocumentOptions{})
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

// upload is a multipart Document upload: the file, and what came before it.
type upload struct {
	metadata   map[string]any
	externalID *string
	name       string
	file       io.Reader
}

// uploadParts reads the optional metadata part, a JSON object, the optional external_id part when
// withExternalID, and up to the part named file, an upload, and returns its filename and its bytes
// capped at the upload limit.
func (s *server) uploadParts(mr *multipart.Reader, withExternalID bool) (upload, error) {
	var up upload
	parts := "the parts are metadata (optional) and file"
	if withExternalID {
		parts = "the parts are metadata and external_id (both optional), then file"
	}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return upload{}, fieldErrors{{Field: "file", Code: "required", Message: "send the file as a multipart part named file"}}
		}
		if err != nil {
			return upload{}, requestError(err)
		}
		switch name := p.FormName(); {
		case name == "file":
			up.name, up.file = p.FileName(), &lastPart{http.MaxBytesReader(nil, p, s.maxUpload), mr}
			return up, nil
		case name == "metadata":
			if up.metadata != nil {
				return upload{}, fieldErrors{{Field: "metadata", Code: "invalid", Message: "send one metadata part"}}
			}
			raw, err := io.ReadAll(io.LimitReader(p, maxJSONBody))
			if err != nil {
				return upload{}, requestError(err)
			}
			if err := json.Unmarshal(raw, &up.metadata); err != nil || up.metadata == nil { // one object, nothing after it
				return upload{}, fieldErrors{{Field: "metadata", Code: "invalid_format", Message: "metadata must be a JSON object"}}
			}
		case name == "external_id" && withExternalID:
			if up.externalID != nil {
				return upload{}, fieldErrors{{Field: "external_id", Code: "invalid", Message: "send one external_id part"}}
			}
			raw, err := io.ReadAll(io.LimitReader(p, maxExternalIDBytes))
			if err != nil {
				return upload{}, requestError(err)
			}
			id := string(raw) // checked by the knowledge module, which says too_long past 255 characters
			up.externalID = &id
		default:
			return upload{}, fieldErrors{{Field: name, Code: "unknown_field", Message: parts}}
		}
	}
}

// maxExternalIDBytes bounds reading an external_id part: past 255 characters of up to 4 bytes
// it is too long anyway.
const maxExternalIDBytes = 4*255 + 1

// lastPart reads the file part and, at its end, makes sure no part follows: a metadata part
// sent after the file would otherwise be dropped. The failure ends the file's read, so nothing
// is stored.
type lastPart struct {
	io.Reader
	mr *multipart.Reader
}

func (l *lastPart) Read(b []byte) (int, error) {
	n, err := l.Reader.Read(b)
	if err != io.EOF {
		return n, err
	}
	p, err := l.mr.NextPart()
	switch {
	case errors.Is(err, io.EOF):
		return n, io.EOF
	case err != nil:
		return n, err
	case p.FormName() == "metadata":
		return n, fieldErrors{{Field: "metadata", Code: "invalid_format", Message: "send the metadata part before the file part"}}
	}
	return n, fieldErrors{{Field: p.FormName(), Code: "unknown_field", Message: "the parts are metadata (optional) and file"}}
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

func (s *server) UpdateDocument(ctx context.Context, req UpdateDocumentRequestObject) (UpdateDocumentResponseObject, error) {
	var patch map[string]any
	if req.Body.Metadata != nil {
		patch = *req.Body.Metadata
	}
	d, err := s.knowledge.UpdateDocument(ctx, knowledge.AnyKnowledgeBase, req.Id, patch, req.Body.Enabled, knowledge.DocumentOptions{})
	if err != nil {
		return nil, err
	}
	return UpdateDocument200JSONResponse(toDocument(d)), nil
}

func (s *server) DeleteDocument(ctx context.Context, req DeleteDocumentRequestObject) (DeleteDocumentResponseObject, error) {
	if err := s.knowledge.DeleteDocument(ctx, knowledge.AnyKnowledgeBase, req.Id); err != nil {
		return nil, err
	}
	return DeleteDocument204Response{}, nil
}

func (s *server) UpdateChunk(ctx context.Context, req UpdateChunkRequestObject) (UpdateChunkResponseObject, error) {
	c, err := s.knowledge.UpdateChunk(ctx, req.Id, req.ChunkId, req.Body.Text, req.Body.Enabled)
	if err != nil {
		return nil, err
	}
	return UpdateChunk200JSONResponse(toChunk(c)), nil
}

func toChunk(c knowledge.Chunk) Chunk {
	return Chunk{Id: c.ID, Position: c.Position, Text: c.Text, TokenCount: c.TokenCount, TextHash: c.TextHash, Enabled: c.Enabled}
}

func (s *server) UpdateDocumentsMetadata(ctx context.Context, req UpdateDocumentsMetadataRequestObject) (UpdateDocumentsMetadataResponseObject, error) {
	docs, err := s.knowledge.UpdateMetadata(ctx, req.Id, req.Body.DocumentIds, req.Body.Metadata)
	if err != nil {
		return nil, err
	}
	out := DocumentList{Items: make([]Document, len(docs))}
	for i, d := range docs {
		out.Items[i] = toDocument(d)
	}
	return UpdateDocumentsMetadata200JSONResponse(out), nil
}

func (s *server) ListMetadataFields(ctx context.Context, req ListMetadataFieldsRequestObject) (ListMetadataFieldsResponseObject, error) {
	fs, err := s.knowledge.Fields(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return ListMetadataFields200JSONResponse(toMetadataFieldList(fs)), nil
}

func toMetadataFieldList(fs []knowledge.Field) MetadataFieldList {
	out := MetadataFieldList{Items: make([]MetadataField, len(fs))}
	for i, f := range fs {
		out.Items[i] = toMetadataField(f)
	}
	return out
}

func (s *server) CreateMetadataField(ctx context.Context, req CreateMetadataFieldRequestObject) (CreateMetadataFieldResponseObject, error) {
	b := req.Body
	f, err := s.knowledge.CreateField(ctx, req.Id, knowledge.FieldInput{Key: b.Key, Label: b.Label, Type: string(b.Type), Required: deref(b.Required), Options: toOptions(b.Options)})
	if err != nil {
		return nil, err
	}
	return CreateMetadataField201JSONResponse(toMetadataField(f)), nil
}

func (s *server) UpdateMetadataField(ctx context.Context, req UpdateMetadataFieldRequestObject) (UpdateMetadataFieldResponseObject, error) {
	b := req.Body
	f, err := s.knowledge.UpdateField(ctx, req.Id, req.Key, knowledge.FieldInput{Label: b.Label, Type: string(b.Type), Required: b.Required, Options: toOptions(b.Options)})
	if err != nil {
		return nil, err
	}
	return UpdateMetadataField200JSONResponse(toMetadataField(f)), nil
}

func (s *server) DeleteMetadataField(ctx context.Context, req DeleteMetadataFieldRequestObject) (DeleteMetadataFieldResponseObject, error) {
	if err := s.knowledge.DeleteField(ctx, req.Id, req.Key); err != nil {
		return nil, err
	}
	return DeleteMetadataField204Response{}, nil
}

func toOptions(in *[]MetadataOption) []knowledge.Option {
	var out []knowledge.Option
	for _, o := range deref(in) {
		out = append(out, knowledge.Option{Key: o.Key, Label: o.Label})
	}
	return out
}

func toMetadataField(f knowledge.Field) MetadataField {
	out := MetadataField{Key: f.Key, Label: f.Label, Type: MetadataFieldType(f.Type), Required: f.Required, Options: []MetadataOption{}, CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt}
	for _, o := range f.Options {
		out.Options = append(out.Options, MetadataOption{Key: o.Key, Label: o.Label})
	}
	return out
}

func (s *server) ListChunks(ctx context.Context, req ListChunksRequestObject) (ListChunksResponseObject, error) {
	page, err := s.chunkPage(ctx, knowledge.AnyKnowledgeBase, req.Id, req.Params)
	if err != nil {
		return nil, err
	}
	return ListChunks200JSONResponse(page), nil
}

// chunkPage lists a Document's Chunks, for the internal and the public API.
func (s *server) chunkPage(ctx context.Context, kbID, id uuid.UUID, p ListChunksParams) (ChunkPage, error) {
	limit := 100
	if p.Limit != nil {
		limit = *p.Limit
	}
	cs, next, err := s.knowledge.ListChunks(ctx, kbID, id, p.Cursor, limit)
	if err != nil {
		return ChunkPage{}, err
	}
	page := ChunkPage{Items: make([]Chunk, len(cs)), NextCursor: next}
	for i, c := range cs {
		page.Items[i] = toChunk(c)
	}
	return page, nil
}

func toKnowledgeBase(kb knowledge.KnowledgeBase) KnowledgeBase {
	ws := make([]Warning, len(kb.Warnings))
	for i, w := range kb.Warnings {
		ws[i] = Warning{Code: w.Code, Field: w.Field, Message: w.Message}
	}
	var re *Reindex
	if r := kb.Reindex; r != nil {
		re = &Reindex{Status: ReindexStatus(r.Status), EmbeddingModelId: r.EmbeddingModelID, Done: r.Done, Total: r.Total, Error: r.Error}
	}
	return KnowledgeBase{
		Id: kb.ID, Name: kb.Name, Description: kb.Description, EmbeddingModelId: kb.EmbeddingModelID, SpeechToTextModelId: kb.SpeechToTextModelID, VectorSize: kb.VectorSize,
		ChunkSize: kb.ChunkSize, ChunkOverlap: kb.ChunkOverlap, Separator: Separator(kb.Separator), ScoreThreshold: kb.ScoreThreshold,
		DocumentCount: kb.DocumentCount, Warnings: ws, Reindex: re, CreatedAt: kb.CreatedAt, UpdatedAt: kb.UpdatedAt,
	}
}

func toDocument(d knowledge.Document) Document {
	return Document{
		Id: d.ID, KnowledgeBaseId: d.KnowledgeBaseID, Title: d.Title, Status: DocumentStatus(d.Status), Enabled: d.Enabled, Error: d.Error,
		ChunkCount: d.ChunkCount, ContentHash: d.ContentHash, FileName: d.FileName, FileSize: d.FileSize,
		ExternalId: d.ExternalID, Metadata: d.Metadata, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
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
