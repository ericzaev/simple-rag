package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/chat"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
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

func (s *server) SetAppPublished(ctx context.Context, req SetAppPublishedRequestObject) (SetAppPublishedResponseObject, error) {
	a, err := s.apps.SetPublished(ctx, req.Id, req.Body.Published)
	if err != nil {
		return nil, err
	}
	return SetAppPublished200JSONResponse(toApp(a)), nil
}

func (s *server) ListChatApps(ctx context.Context, _ ListChatAppsRequestObject) (ListChatAppsResponseObject, error) {
	as, err := s.apps.ListVisible(ctx, currentUser(ctx))
	if err != nil {
		return nil, err
	}
	out := ChatAppList{Items: make([]ChatApp, len(as))}
	for i, a := range as {
		out.Items[i] = ChatApp{Id: a.ID, Name: a.Name, Description: a.Description, Published: a.Published, VoiceInput: a.SpeechToTextModelID != nil}
	}
	return ListChatApps200JSONResponse(out), nil
}

func (s *server) PreviewApp(ctx context.Context, req PreviewAppRequestObject) (PreviewAppResponseObject, error) {
	turn, err := s.chat.StartPreview(ctx, req.Id, currentUser(ctx).ID, deref(req.Body.ConversationId), req.Body.Question)
	if err != nil {
		return nil, err
	}
	return answerStream{ctx: ctx, turn: turn, trace: true}, nil
}

func (s *server) SendMessage(ctx context.Context, req SendMessageRequestObject) (SendMessageResponseObject, error) {
	turn, err := s.chat.Start(ctx, userCaller(ctx), req.Id, deref(req.Body.ConversationId), req.Body.Question, nil)
	if err != nil {
		return nil, err
	}
	return answerStream{ctx: ctx, turn: turn}, nil
}

// TranscribeQuestion takes the one part named file; see the operation in api/openapi.yaml.
func (s *server) TranscribeQuestion(ctx context.Context, req TranscribeQuestionRequestObject) (TranscribeQuestionResponseObject, error) {
	defer drainBody(ctx)
	_, file, err := s.filePart(req.Body)
	if err != nil {
		return nil, err
	}
	text, err := s.chat.Transcribe(ctx, userCaller(ctx), req.Id, file)
	if err != nil {
		return nil, err
	}
	return TranscribeQuestion200JSONResponse(Transcript{Text: text}), nil
}

func (s *server) ListConversations(ctx context.Context, req ListConversationsRequestObject) (ListConversationsResponseObject, error) {
	page, err := s.conversationPage(ctx, userCaller(ctx), req.Id, req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	return ListConversations200JSONResponse(page), nil
}

func (s *server) conversationPage(ctx context.Context, c chat.Caller, appID uuid.UUID, cursor *string, lim *int) (ConversationPage, error) {
	cs, next, err := s.chat.Conversations(ctx, c, appID, deref(cursor), limit(lim))
	if err != nil {
		return ConversationPage{}, err
	}
	out := ConversationPage{Items: make([]ConversationSummary, len(cs)), NextCursor: nonEmpty(next)}
	for i, c := range cs {
		out.Items[i] = ConversationSummary{Id: c.ID, AppId: c.AppID, FirstQuestion: c.FirstQuestion, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
	}
	return out, nil
}

// userCaller is the logged-in User as a chat caller.
func userCaller(ctx context.Context) chat.Caller { return chat.Caller{User: currentUser(ctx)} }

func (s *server) GetConversation(ctx context.Context, req GetConversationRequestObject) (GetConversationResponseObject, error) {
	c, err := s.chat.Conversation(ctx, userCaller(ctx), req.Id)
	if err != nil {
		return nil, err
	}
	return GetConversation200JSONResponse(Conversation{Id: c.ID, AppId: c.AppID, Preview: c.Preview, CreatedAt: c.CreatedAt, Messages: toMessages(c.Messages, false)}), nil
}

func (s *server) SetFeedback(ctx context.Context, req SetFeedbackRequestObject) (SetFeedbackResponseObject, error) {
	if err := s.chat.SetFeedback(ctx, userCaller(ctx), req.Id, string(req.Body.Rating)); err != nil {
		return nil, err
	}
	return SetFeedback204Response{}, nil
}

func (s *server) ListAppLogs(ctx context.Context, req ListAppLogsRequestObject) (ListAppLogsResponseObject, error) {
	ls, next, err := s.chat.Logs(ctx, req.Id, deref(req.Params.Cursor), limit(req.Params.Limit))
	if err != nil {
		return nil, err
	}
	out := LogConversationPage{Items: make([]LogConversationSummary, len(ls)), NextCursor: nonEmpty(next)}
	for i, l := range ls {
		out.Items[i] = LogConversationSummary{
			Id: l.ID, UserId: l.UserID, UserEmail: l.UserEmail, EndUser: l.EndUser, FirstQuestion: l.FirstQuestion, MessageCount: l.MessageCount,
			FeedbackUp: l.FeedbackUp, FeedbackDown: l.FeedbackDown, NoContext: l.NoContext, NoCategory: l.NoCategory, RetriedWithoutFilters: l.RetriedWithoutFilters,
			Categories: l.Categories, TotalTokens: l.TotalTokens,
			CreatedAt: l.CreatedAt, UpdatedAt: l.UpdatedAt,
		}
		if l.Latency != nil {
			ms := int(l.Latency.Milliseconds())
			out.Items[i].LatencyMs = &ms
		}
	}
	return ListAppLogs200JSONResponse(out), nil
}

func (s *server) GetLog(ctx context.Context, req GetLogRequestObject) (GetLogResponseObject, error) {
	c, err := s.chat.Log(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return GetLog200JSONResponse(LogConversation{
		Id: c.ID, AppId: c.AppID, UserId: c.UserID, UserEmail: c.UserEmail, EndUser: c.EndUser, CreatedAt: c.CreatedAt, Messages: toMessages(c.Messages, true),
	}), nil
}

// toMessages maps Messages; withTrace adds each answer's trace and usage, for the logs.
func toMessages(ms []chat.Message, withTrace bool) []Message {
	out := make([]Message, len(ms))
	for i, m := range ms {
		out[i] = Message{
			Id: m.ID, Role: MessageRole(m.Role), Content: m.Content, Interrupted: m.Interrupted, NoContext: m.NoContext,
			Feedback: (*Feedback)(m.Feedback), Citations: toRetrieved(m.Citations), CreatedAt: m.CreatedAt, Images: toImageLinks(m.Images),
			Suggestions: suggested(m.Suggestions),
		}
		if withTrace && m.Role == "answer" {
			out[i].Trace = &PreviewTrace{
				Classification: toClassification(m.Classification), Chunks: toRetrieved(m.Chunks), ApiFilters: toConditions(m.APIFilters),
				RetrievalMs: int(m.RetrievalTime.Milliseconds()), GenerationMs: int(m.GenerationTime.Milliseconds()),
				Suggestions: toSuggestions(m.Suggestions),
			}
			out[i].Usage = toUsage(m.Usage)
		}
	}
	return out
}

// toImageLinks is nil, so `images` is left out, outside the /v1 API.
func toImageLinks(ls []chat.ImageLink) *[]SignedImage {
	if ls == nil {
		return nil
	}
	out := make([]SignedImage, len(ls))
	for i, l := range ls {
		out[i] = SignedImage{ImageId: l.ID, Url: l.URL}
	}
	return &out
}

func toUsage(u *provider.TokenUsage) *TokenUsage {
	if u == nil {
		return nil
	}
	return &TokenUsage{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, TotalTokens: u.TotalTokens}
}

// nonEmpty is nil for "", so an absent next_cursor marks the last page.
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func limit(l *int) int {
	if l == nil {
		return 50
	}
	return *l
}

// answerStream writes the answer as SSE (ADR 0008: the strict server cannot stream).
// Preview answers end with the trace.
type answerStream struct {
	ctx   context.Context
	turn  *chat.Turn
	trace bool
}

func (p answerStream) VisitPreviewAppResponse(w http.ResponseWriter) error    { return p.write(w) }
func (p answerStream) VisitSendMessageResponse(w http.ResponseWriter) error   { return p.write(w) }
func (p answerStream) VisitV1SendMessageResponse(w http.ResponseWriter) error { return p.write(w) }

func (p answerStream) write(w http.ResponseWriter) error {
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
	saved := true
	save := func(a chat.Answer) {
		if err := t.Save(p.ctx, a); err != nil {
			saved = false
			logger(p.ctx).Error("saving the answer", "err", err) // the client already has it, or has left
		}
	}
	if send("start", ChatStartEvent{ConversationId: t.ConversationID, MessageId: t.MessageID}) != nil {
		if err := t.Abandon(p.ctx); err != nil {
			logger(p.ctx).Error("saving the abandoned answer", "err", err)
		}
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
	end := ChatMessageEndEvent{
		ConversationId: t.ConversationID, MessageId: t.MessageID, Answer: a.Text, Citations: toRetrieved(a.Citations),
		NoContext: a.NoContext, Usage: toUsage(a.Usage), Images: toImageLinks(a.Images),
	}
	if c := t.Classification; c != nil {
		end.Category, end.StandaloneQuestion, end.RetriedWithoutFilters = c.Category, &c.StandaloneQuestion, c.RetriedWithoutFilters
	}
	if p.trace {
		end.Trace = &PreviewTrace{
			Classification: toClassification(t.Classification), Chunks: toRetrieved(t.Chunks), ApiFilters: toConditions(t.APIFilters),
			RetrievalMs: int(t.RetrievalTime.Milliseconds()), GenerationMs: int(a.GenerationTime.Milliseconds()),
			SystemMessage: nonEmpty(a.SystemMessage),
		}
	}
	if send("message_end", end) != nil || !saved {
		return nil
	}

	// Suggested Questions come once the answer is complete and saved, so it never waits for them.
	// They are stored even when the client leaves meanwhile, and sent only if it is still there.
	s, err := t.Suggest(p.ctx, a)
	if err != nil {
		logger(p.ctx).Error("saving the suggested questions", "err", err)
	}
	if s == nil || p.ctx.Err() != nil {
		return nil
	}
	ev := ChatSuggestionsEvent{Suggestions: suggested(s)}
	if p.trace {
		ev.Trace = toSuggestions(s)
	}
	if len(ev.Suggestions) > 0 || p.trace {
		_ = send("suggestions", ev)
	}
	return nil
}

func toClassification(c *chat.Classification) *Classification {
	if c == nil {
		return nil
	}
	return &Classification{
		Category: c.Category, Question: c.Question, StandaloneQuestion: c.StandaloneQuestion, Failed: c.Failed, FixedReply: c.FixedReply,
		Error: nonEmpty(c.Error), ClassificationMs: int(c.Time.Milliseconds()), Usage: toUsage(c.Usage),
		StaticFilter: toConditions(c.StaticFilter), Filters: toConditions(c.Filters), RetriedWithoutFilters: c.RetriedWithoutFilters,
	}
}

// suggested is the Suggested Questions offered: empty, not null, when none were.
func suggested(s *chat.Suggestions) []string {
	if s == nil {
		return []string{}
	}
	return append([]string{}, s.Questions...)
}

func toSuggestions(s *chat.Suggestions) *SuggestedQuestions {
	if s == nil {
		return nil
	}
	return &SuggestedQuestions{
		Questions: suggested(s), Failed: s.Failed, Error: nonEmpty(s.Error), SuggestionsMs: int(s.Time.Milliseconds()), Usage: toUsage(s.Usage),
	}
}

// toConditions is empty, not null, for no filter (and in snapshots stored before filters existed).
func toConditions(cs []knowledge.Condition) []MetadataCondition {
	out := []MetadataCondition{}
	for _, c := range cs {
		out = append(out, MetadataCondition{Field: c.Field, Op: MetadataConditionOp(c.Op), Value: c.Value})
	}
	return out
}

func toRetrieved(cs []chat.Chunk) []RetrievedChunk {
	out := make([]RetrievedChunk, len(cs))
	for i, c := range cs {
		out[i] = RetrievedChunk{
			N: c.N, ChunkId: c.ChunkID, DocumentId: c.DocumentID, DocumentTitle: c.DocumentTitle,
			KnowledgeBaseId: c.KnowledgeBaseID, Text: c.Text, Score: c.Score, ImageIds: c.ImageIDs,
		}
		if out[i].ImageIds == nil { // a snapshot stored before Images existed
			out[i].ImageIds = []uuid.UUID{}
		}
		out[i].Metadata = toRetrievedMetadata(c.Metadata)
		docs, total := c.AllDocuments()
		out[i].DocumentsTotal = total
		for _, d := range docs {
			out[i].Documents = append(out[i].Documents, RetrievedDocument{
				DocumentId: d.DocumentID, DocumentTitle: d.DocumentTitle, KnowledgeBaseId: d.KnowledgeBaseID, Metadata: toRetrievedMetadata(d.Metadata),
			})
		}
	}
	return out
}

// toRetrievedMetadata is empty, not null, in snapshots stored before Metadata existed.
func toRetrievedMetadata(ms []knowledge.MetadataValue) []RetrievedMetadata {
	out := []RetrievedMetadata{}
	for _, m := range ms {
		out = append(out, RetrievedMetadata{Key: m.Key, Label: m.Label, Type: MetadataFieldType(m.Type), Value: m.Value})
	}
	return out
}

func appSettings(b *AppInput) apps.Settings {
	s := apps.Settings{
		Name: b.Name, Description: deref(b.Description), SystemPrompt: deref(b.SystemPrompt), ChatModelID: b.ChatModelId,
		Temperature: b.Temperature, MaxTokens: b.MaxTokens, HistoryWindow: b.HistoryWindow, TopK: b.TopK,
		NotFoundReply: b.NotFoundReply, KnowledgeBaseIDs: b.KnowledgeBaseIds, SpeechToTextModelID: b.SpeechToTextModelId,
		ClassificationModelID: b.ClassificationModelId, NoCategoryReply: b.NoCategoryReply, SuggestedQuestions: deref(b.SuggestedQuestions),
	}
	for _, c := range deref(b.Categories) {
		var filter []knowledge.Condition
		for _, f := range deref(c.Filter) {
			filter = append(filter, knowledge.Condition{Field: f.Field, Op: string(f.Op), Value: f.Value})
		}
		s.Categories = append(s.Categories, apps.Category{Name: c.Name, Description: c.Description, KnowledgeBaseIDs: c.KnowledgeBaseIds, Filter: filter})
	}
	return s
}

func toApp(a apps.App) App {
	out := App{
		Id: a.ID, Name: a.Name, Description: a.Description, SystemPrompt: a.SystemPrompt, ChatModelId: a.ChatModelID,
		Temperature: a.Temperature, MaxTokens: a.MaxTokens, HistoryWindow: a.HistoryWindow, TopK: a.TopK,
		NotFoundReply: a.NotFoundReply, KnowledgeBaseIds: a.KnowledgeBaseIDs, SpeechToTextModelId: a.SpeechToTextModelID, Published: a.Published, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		ClassificationModelId: a.ClassificationModelID, NoCategoryReply: a.NoCategoryReply, Categories: make([]Category, len(a.Categories)),
		SuggestedQuestions: a.SuggestedQuestions,
	}
	for i, c := range a.Categories {
		out.Categories[i] = Category{Name: c.Name, Description: c.Description, KnowledgeBaseIds: c.KnowledgeBaseIDs, Filter: toConditions(c.Filter)}
	}
	return out
}
