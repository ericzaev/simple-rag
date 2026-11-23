package httpapi

import (
	"context"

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
		Separator: string(b.Separator), ScoreThreshold: b.ScoreThreshold,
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
		Separator: string(b.Separator), ScoreThreshold: b.ScoreThreshold,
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
		Id: kb.ID, Name: kb.Name, Description: kb.Description, EmbeddingModelId: kb.EmbeddingModelID, VectorSize: kb.VectorSize,
		ChunkSize: kb.ChunkSize, ChunkOverlap: kb.ChunkOverlap, Separator: Separator(kb.Separator), ScoreThreshold: kb.ScoreThreshold,
		DocumentCount: kb.DocumentCount, Warnings: ws, CreatedAt: kb.CreatedAt, UpdatedAt: kb.UpdatedAt,
	}
}

func toDocument(d knowledge.Document) Document {
	return Document{
		Id: d.ID, KnowledgeBaseId: d.KnowledgeBaseID, Title: d.Title, Status: DocumentStatus(d.Status), Error: d.Error,
		ChunkCount: d.ChunkCount, ContentHash: d.ContentHash, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}
