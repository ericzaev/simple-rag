package httpapi

import (
	"context"

	"rag-assistant/server/internal/apikey"
	"rag-assistant/server/internal/knowledge"
)

// The /v1 API. requireAPIKey has already checked that the key is scoped to req.KbId; the knowledge
// module answers 404 for a Document id of another Knowledge Base.

func (s *server) ListKnowledgeBaseApiKeys(ctx context.Context, req ListKnowledgeBaseApiKeysRequestObject) (ListKnowledgeBaseApiKeysResponseObject, error) {
	keys, err := s.apiKeys.List(ctx, apikey.Scope{Kind: apikey.KnowledgeBase, ID: req.Id})
	if err != nil {
		return nil, err
	}
	out := ApiKeyList{Items: make([]ApiKey, len(keys))}
	for i, k := range keys {
		out.Items[i] = toAPIKey(k)
	}
	return ListKnowledgeBaseApiKeys200JSONResponse(out), nil
}

func (s *server) CreateKnowledgeBaseApiKey(ctx context.Context, req CreateKnowledgeBaseApiKeyRequestObject) (CreateKnowledgeBaseApiKeyResponseObject, error) {
	k, secret, err := s.apiKeys.Create(ctx, apikey.Scope{Kind: apikey.KnowledgeBase, ID: req.Id}, req.Body.Name)
	if err != nil {
		return nil, err
	}
	return CreateKnowledgeBaseApiKey201JSONResponse{ApiKey: toAPIKey(k), Secret: secret}, nil
}

func (s *server) RevokeApiKey(ctx context.Context, req RevokeApiKeyRequestObject) (RevokeApiKeyResponseObject, error) {
	if err := s.apiKeys.Revoke(ctx, req.Id); err != nil {
		return nil, err
	}
	return RevokeApiKey204Response{}, nil
}

func toAPIKey(k apikey.Key) ApiKey {
	return ApiKey{Id: k.ID, Name: k.Name, Scope: ApiKeyScope(k.Scope.Kind), ScopeId: k.Scope.ID, Mask: k.Mask, CreatedAt: k.CreatedAt, RevokedAt: k.RevokedAt}
}

func (s *server) V1ListMetadataFields(ctx context.Context, req V1ListMetadataFieldsRequestObject) (V1ListMetadataFieldsResponseObject, error) {
	fs, err := s.knowledge.Fields(ctx, req.KbId)
	if err != nil {
		return nil, err
	}
	return V1ListMetadataFields200JSONResponse(toMetadataFieldList(fs)), nil
}

func (s *server) V1ListDocuments(ctx context.Context, req V1ListDocumentsRequestObject) (V1ListDocumentsResponseObject, error) {
	page, err := s.documentPage(ctx, req.KbId, ListDocumentsParams(req.Params))
	if err != nil {
		return nil, err
	}
	return V1ListDocuments200JSONResponse(page), nil
}

func (s *server) V1CreateDocument(ctx context.Context, req V1CreateDocumentRequestObject) (V1CreateDocumentResponseObject, error) {
	opts := knowledge.DocumentOptions{Complete: true}
	var d knowledge.Document
	var err error
	switch {
	case req.JSONBody != nil:
		b := req.JSONBody
		opts.ExternalID = b.ExternalId
		d, err = s.knowledge.CreateTextDocument(ctx, req.KbId, b.Title, b.Text, deref(b.Metadata), opts)
	case req.MultipartBody != nil:
		defer drainBody(ctx)
		var up upload
		if up, err = s.uploadParts(req.MultipartBody, true); err != nil {
			return nil, err
		}
		opts.ExternalID = up.externalID
		d, err = s.knowledge.UploadDocument(ctx, req.KbId, up.name, up.metadata, up.file, opts)
	default:
		return nil, errUnsupportedBody
	}
	if err != nil {
		return nil, err
	}
	return V1CreateDocument202JSONResponse(toDocument(d)), nil
}

func (s *server) V1PutDocument(ctx context.Context, req V1PutDocumentRequestObject) (V1PutDocumentResponseObject, error) {
	var c knowledge.Content
	var metadata map[string]any
	switch {
	case req.JSONBody != nil:
		c, metadata = knowledge.Content{Title: req.JSONBody.Title, Text: req.JSONBody.Text}, deref(req.JSONBody.Metadata)
	case req.MultipartBody != nil:
		defer drainBody(ctx)
		up, err := s.uploadParts(req.MultipartBody, false)
		if err != nil {
			return nil, err
		}
		c, metadata = knowledge.Content{Name: up.name, File: up.file}, up.metadata
	default:
		return nil, errUnsupportedBody
	}
	d, o, err := s.knowledge.PutDocument(ctx, req.KbId, req.ExternalId, c, metadata)
	if err != nil {
		return nil, err
	}
	switch u := toUpserted(d, o); o {
	case knowledge.Created:
		return V1PutDocument201JSONResponse(u), nil
	case knowledge.Reindexing:
		return V1PutDocument202JSONResponse(u), nil
	default:
		return V1PutDocument200JSONResponse(u), nil
	}
}

func (s *server) V1ReplaceDocumentContent(ctx context.Context, req V1ReplaceDocumentContentRequestObject) (V1ReplaceDocumentContentResponseObject, error) {
	var c knowledge.Content
	switch {
	case req.JSONBody != nil:
		c = knowledge.Content{Title: deref(req.JSONBody.Title), Text: req.JSONBody.Text}
	case req.MultipartBody != nil:
		defer drainBody(ctx)
		name, file, err := s.filePart(req.MultipartBody)
		if err != nil {
			return nil, err
		}
		c = knowledge.Content{Name: name, File: file}
	default:
		return nil, errUnsupportedBody
	}
	d, o, err := s.knowledge.ReplaceContent(ctx, req.KbId, req.Id, c)
	if err != nil {
		return nil, err
	}
	if o == knowledge.Reindexing {
		return V1ReplaceDocumentContent202JSONResponse(toUpserted(d, o)), nil
	}
	return V1ReplaceDocumentContent200JSONResponse(toUpserted(d, o)), nil
}

func (s *server) V1GetDocument(ctx context.Context, req V1GetDocumentRequestObject) (V1GetDocumentResponseObject, error) {
	d, err := s.knowledge.DocumentOf(ctx, req.KbId, req.Id)
	if err != nil {
		return nil, err
	}
	return V1GetDocument200JSONResponse(toDocument(d)), nil
}

func (s *server) V1UpdateDocument(ctx context.Context, req V1UpdateDocumentRequestObject) (V1UpdateDocumentResponseObject, error) {
	var patch map[string]any
	if req.Body.Metadata != nil {
		patch = *req.Body.Metadata
	}
	d, err := s.knowledge.UpdateDocument(ctx, req.KbId, req.Id, patch, req.Body.Enabled, knowledge.DocumentOptions{Complete: true})
	if err != nil {
		return nil, err
	}
	return V1UpdateDocument200JSONResponse(toDocument(d)), nil
}

func (s *server) V1DeleteDocument(ctx context.Context, req V1DeleteDocumentRequestObject) (V1DeleteDocumentResponseObject, error) {
	if err := s.knowledge.DeleteDocument(ctx, req.KbId, req.Id); err != nil {
		return nil, err
	}
	return V1DeleteDocument204Response{}, nil
}

func (s *server) V1DeleteDocumentByExternalId(ctx context.Context, req V1DeleteDocumentByExternalIdRequestObject) (V1DeleteDocumentByExternalIdResponseObject, error) {
	if err := s.knowledge.DeleteByExternalID(ctx, req.KbId, req.ExternalId); err != nil {
		return nil, err
	}
	return V1DeleteDocumentByExternalId204Response{}, nil
}

func (s *server) V1ListChunks(ctx context.Context, req V1ListChunksRequestObject) (V1ListChunksResponseObject, error) {
	page, err := s.chunkPage(ctx, req.KbId, req.Id, ListChunksParams(req.Params))
	if err != nil {
		return nil, err
	}
	return V1ListChunks200JSONResponse(page), nil
}

func toUpserted(d knowledge.Document, o knowledge.Outcome) UpsertedDocument {
	v := toDocument(d)
	return UpsertedDocument{
		Id: v.Id, KnowledgeBaseId: v.KnowledgeBaseId, Title: v.Title, Status: v.Status, Enabled: v.Enabled, Error: v.Error,
		ChunkCount: v.ChunkCount, ContentHash: v.ContentHash, FileName: v.FileName, FileSize: v.FileSize,
		ExternalId: v.ExternalId, Metadata: v.Metadata, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
		Unchanged: o == knowledge.Unchanged,
	}
}
