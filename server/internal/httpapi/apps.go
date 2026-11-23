package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/chat"
)

func (s *server) ListApps(ctx context.Context, _ ListAppsRequestObject) (ListAppsResponseObject, error) {
	as, err := s.apps.List(ctx)
	if err != nil {
		return nil, err
	}
	out := AppList{Items: make([]App, len(as))}
	for i, a := range as {
		out.Items[i] = toApp(a)
	}
	return ListApps200JSONResponse(out), nil
}

func (s *server) CreateApp(ctx context.Context, req CreateAppRequestObject) (CreateAppResponseObject, error) {
	a, err := s.apps.Create(ctx, appSettings(req.Body))
	if err != nil {
		return nil, err
	}
	return CreateApp201JSONResponse(toApp(a)), nil
}

func (s *server) GetApp(ctx context.Context, req GetAppRequestObject) (GetAppResponseObject, error) {
	a, err := s.apps.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return GetApp200JSONResponse(toApp(a)), nil
}

func (s *server) UpdateApp(ctx context.Context, req UpdateAppRequestObject) (UpdateAppResponseObject, error) {
	a, err := s.apps.Update(ctx, req.Id, appSettings(req.Body))
	if err != nil {
		return nil, err
	}
	return UpdateApp200JSONResponse(toApp(a)), nil
}

func (s *server) PreviewApp(ctx context.Context, req PreviewAppRequestObject) (PreviewAppResponseObject, error) {
	turn, err := s.chat.StartPreview(ctx, req.Id, currentUser(ctx).ID, req.Body.Question)
	if err != nil {
		return nil, err
	}
	return previewStream{ctx, turn}, nil
}

func (s *server) GetConversation(ctx context.Context, req GetConversationRequestObject) (GetConversationResponseObject, error) {
	c, err := s.chat.Conversation(ctx, req.Id, currentUser(ctx).ID)
	if err != nil {
		return nil, err
	}
	out := Conversation{Id: c.ID, AppId: c.AppID, Preview: c.Preview, CreatedAt: c.CreatedAt, Messages: make([]Message, len(c.Messages))}
	for i, m := range c.Messages {
		out.Messages[i] = Message{Id: m.ID, Role: MessageRole(m.Role), Content: m.Content, Interrupted: m.Interrupted, NoContext: m.NoContext, CreatedAt: m.CreatedAt}
	}
	return GetConversation200JSONResponse(out), nil
}

// previewStream writes the answer as SSE (ADR 0008: the strict server cannot stream).
type previewStream struct {
	ctx  context.Context
	turn *chat.Turn
}

func (p previewStream) VisitPreviewAppResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	left := false // a write failed: the client is gone, even if ctx doesn't know yet
	send := func(event string, v any) error {
		b, err := json.Marshal(v)
		if err == nil {
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		if err == nil {
			err = rc.Flush()
		}
		left = left || err != nil
		return err
	}

	t := p.turn
	save := func(a chat.Answer) {
		if err := t.Save(p.ctx, a); err != nil {
			logger(p.ctx).Error("saving the preview answer", "err", err) // the client already has it, or has left
		}
	}
	if send("start", ChatStartEvent{ConversationId: t.ConversationID, MessageId: t.MessageID}) != nil {
		save(chat.Answer{Interrupted: true})
		return nil
	}
	a, err := t.Answer(p.ctx, func(d string) error { return send("message", ChatMessageEvent{Text: d}) })
	save(a)
	if left || p.ctx.Err() != nil {
		return nil // the client left; the partial answer is saved
	}
	if err != nil {
		_, resp := errorResponse(p.ctx, err)
		body, _ := resp.(Error) // an answer never fails validation, so never a 422
		_ = send("error", ChatErrorEvent{
			ConversationId: t.ConversationID, MessageId: t.MessageID,
			Code: body.Error.Code, Message: body.Error.Message, RequestId: body.Error.RequestId,
		})
		return nil
	}
	trace := PreviewTrace{Chunks: toRetrieved(t.Chunks), RetrievalMs: int(t.RetrievalTime.Milliseconds()), GenerationMs: int(a.GenerationTime.Milliseconds())}
	end := ChatMessageEndEvent{
		ConversationId: t.ConversationID, MessageId: t.MessageID, Answer: a.Text, Citations: toRetrieved(a.Citations),
		NoContext: a.NoContext, Trace: &trace,
	}
	if a.Usage != nil {
		end.Usage = &TokenUsage{PromptTokens: a.Usage.PromptTokens, CompletionTokens: a.Usage.CompletionTokens, TotalTokens: a.Usage.TotalTokens}
	}
	_ = send("message_end", end)
	return nil
}

func toRetrieved(cs []chat.Chunk) []RetrievedChunk {
	out := make([]RetrievedChunk, len(cs))
	for i, c := range cs {
		out[i] = RetrievedChunk{
			N: c.N, ChunkId: c.ChunkID, DocumentId: c.DocumentID, DocumentTitle: c.DocumentTitle,
			KnowledgeBaseId: c.KnowledgeBaseID, Text: c.Text, Score: c.Score,
		}
	}
	return out
}

func appSettings(b *AppInput) apps.Settings {
	return apps.Settings{
		Name: b.Name, Description: deref(b.Description), SystemPrompt: deref(b.SystemPrompt), ChatModelID: b.ChatModelId,
		Temperature: b.Temperature, MaxTokens: b.MaxTokens, HistoryWindow: b.HistoryWindow, TopK: b.TopK,
		NotFoundReply: b.NotFoundReply, KnowledgeBaseIDs: b.KnowledgeBaseIds,
	}
}

func toApp(a apps.App) App {
	return App{
		Id: a.ID, Name: a.Name, Description: a.Description, SystemPrompt: a.SystemPrompt, ChatModelId: a.ChatModelID,
		Temperature: a.Temperature, MaxTokens: a.MaxTokens, HistoryWindow: a.HistoryWindow, TopK: a.TopK,
		NotFoundReply: a.NotFoundReply, KnowledgeBaseIds: a.KnowledgeBaseIDs, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}
