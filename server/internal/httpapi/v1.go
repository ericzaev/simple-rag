package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"rag-assistant/server/internal/apikey"
	"rag-assistant/server/internal/chat"
	"rag-assistant/server/internal/knowledge"
)

// The /v1 API. requireAPIKey has already checked that the key is scoped to req.KbId; the knowledge
// module answers 404 for a Document id of another Knowledge Base.

func (s *server) ListKnowledgeBaseApiKeys(ctx context.Context, req ListKnowledgeBaseApiKeysRequestObject) (ListKnowledgeBaseApiKeysResponseObject, error) {
	out, err := s.apiKeyList(ctx, apikey.Scope{Kind: apikey.KnowledgeBase, ID: req.Id})
	if err != nil {
		return nil, err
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

func (s *server) ListAppApiKeys(ctx context.Context, req ListAppApiKeysRequestObject) (ListAppApiKeysResponseObject, error) {
	out, err := s.apiKeyList(ctx, apikey.Scope{Kind: apikey.App, ID: req.Id})
	if err != nil {
		return nil, err
	}
	return ListAppApiKeys200JSONResponse(out), nil
}

func (s *server) CreateAppApiKey(ctx context.Context, req CreateAppApiKeyRequestObject) (CreateAppApiKeyResponseObject, error) {
	k, secret, err := s.apiKeys.Create(ctx, apikey.Scope{Kind: apikey.App, ID: req.Id}, req.Body.Name)
	if err != nil {
		return nil, err
	}
	return CreateAppApiKey201JSONResponse{ApiKey: toAPIKey(k), Secret: secret}, nil
}

func (s *server) apiKeyList(ctx context.Context, scope apikey.Scope) (ApiKeyList, error) {
	keys, err := s.apiKeys.List(ctx, scope)
	if err != nil {
		return ApiKeyList{}, err
	}
	out := ApiKeyList{Items: make([]ApiKey, len(keys))}
	for i, k := range keys {
		out.Items[i] = toAPIKey(k)
	}
	return out, nil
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

// The App scope. requireAPIKey has already checked that the key is scoped to req.AppId; the End
// User is that App's, so chat answers 404 for anything of another App or End User.

// apiCaller is an App's API Key speaking for the End User endUser ("" when none is named).
func apiCaller(appID uuid.UUID, endUser string) chat.Caller {
	return chat.Caller{App: appID, EndUser: endUser}
}

func (s *server) V1SendMessage(ctx context.Context, req V1SendMessageRequestObject) (V1SendMessageResponseObject, error) {
	b := req.Body
	var filters []knowledge.Condition
	for _, c := range deref(b.Filters) {
		filters = append(filters, knowledge.Condition{Field: c.Field, Op: string(c.Op), Value: c.Value})
	}
	turn, err := s.chat.Start(ctx, apiCaller(req.AppId, b.EndUser), req.AppId, deref(b.ConversationId), b.Question, filters)
	if err != nil {
		return nil, err
	}
	return answerStream{ctx: ctx, turn: turn}, nil
}

func (s *server) V1ListConversations(ctx context.Context, req V1ListConversationsRequestObject) (V1ListConversationsResponseObject, error) {
	page, err := s.conversationPage(ctx, apiCaller(req.AppId, req.Params.EndUser), req.AppId, req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	return V1ListConversations200JSONResponse(page), nil
}

func (s *server) V1GetConversation(ctx context.Context, req V1GetConversationRequestObject) (V1GetConversationResponseObject, error) {
	c, err := s.chat.Conversation(ctx, apiCaller(req.AppId, req.Params.EndUser), req.Id)
	if err != nil {
		return nil, err
	}
	return V1GetConversation200JSONResponse(Conversation{Id: c.ID, AppId: c.AppID, Preview: c.Preview, CreatedAt: c.CreatedAt, Messages: toMessages(c.Messages, false)}), nil
}

func (s *server) V1SetFeedback(ctx context.Context, req V1SetFeedbackRequestObject) (V1SetFeedbackResponseObject, error) {
	if err := s.chat.SetFeedback(ctx, apiCaller(req.AppId, req.Body.EndUser), req.Id, string(req.Body.Rating)); err != nil {
		return nil, err
	}
	return V1SetFeedback204Response{}, nil
}

// V1TranscribeQuestion takes the one part named file, as TranscribeQuestion.
func (s *server) V1TranscribeQuestion(ctx context.Context, req V1TranscribeQuestionRequestObject) (V1TranscribeQuestionResponseObject, error) {
	defer drainBody(ctx)
	_, file, err := s.filePart(req.Body)
	if err != nil {
		return nil, err
	}
	text, err := s.chat.Transcribe(ctx, apiCaller(req.AppId, ""), req.AppId, file)
	if err != nil {
		return nil, err
	}
	return V1TranscribeQuestion200JSONResponse(Transcript{Text: text}), nil
}

// V1GetImage serves an Image to whoever holds a URL chat signed: no API Key.
func (s *server) V1GetImage(ctx context.Context, req V1GetImageRequestObject) (V1GetImageResponseObject, error) {
	img, err := s.chat.SignedImage(ctx, req.Id, req.Params.Exp, req.Params.Sig)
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

func (i imageFile) VisitV1GetImageResponse(w http.ResponseWriter) error {
	return i.VisitGetImageResponse(w)
}
