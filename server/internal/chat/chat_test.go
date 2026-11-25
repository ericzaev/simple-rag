package chat_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

type client struct {
	t   *testing.T
	app *testkit.App
	c   *http.Client
}

func newAdmin(t *testing.T, env ...string) client {
	t.Helper()
	app := testkit.NewApp(t, env...)
	return client{t, app, app.SetupAdmin(t)}
}

func (c client) must(want int, method, path string, body any) []byte {
	c.t.Helper()
	res, b := c.app.Call(c.t, c.c, method, path, body)
	if res.StatusCode != want {
		c.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, res.StatusCode, b)
	}
	return b
}

const (
	payment  = "Срок оплаты по договору поставки составляет 30 банковских дней."
	services = "Срок оплаты по договору услуг составляет 10 дней после акта."
	sign     = "Дорожный знак 1.13 обозначает крутой спуск."
	question = "Какой срок оплаты по договору поставки?"
)

type world struct {
	client
	provID uuid.UUID
	kbID   uuid.UUID
	appID  uuid.UUID
	embID  uuid.UUID
	chatID uuid.UUID
	docs   map[string]uuid.UUID // by text
}

// newWorld is an Admin with a Knowledge Base holding texts, all ready, and an App on it.
// streamUsage sets the chat Model's capability flag.
func newWorld(t *testing.T, streamUsage bool, texts ...string) world {
	t.Helper()
	return newWorldIn(t, nil, streamUsage, texts...)
}

// newWorldIn is newWorld on a server started with env (KEY=value).
func newWorldIn(t *testing.T, env []string, streamUsage bool, texts ...string) world {
	t.Helper()
	w := world{client: newAdmin(t, env...), docs: map[string]uuid.UUID{}}
	p := testkit.Decode[httpapi.Provider](t, w.must(http.StatusCreated, "POST", "/api/providers", map[string]any{"name": "Fake", "base_url": w.app.OpenAI.URL}))
	models := "/api/providers/" + p.Id.String() + "/models"
	emb := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", models, map[string]any{"name": "fake-embedding", "type": "embedding"}))
	chat := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", models, map[string]any{"name": "fake-chat", "type": "chat", "stream_usage": streamUsage}))
	w.provID, w.embID, w.chatID = p.Id, emb.Id, chat.Id
	w.kbID = w.addKB("Договоры", 0.4, texts...)
	w.appID = testkit.Decode[httpapi.App](t, w.must(http.StatusCreated, "POST", "/api/apps", map[string]any{
		"name": "Юрбот", "system_prompt": "Ты — юридический ассистент компании.", "chat_model_id": chat.Id,
		"temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": []uuid.UUID{w.kbID},
	})).Id
	return w
}

// addKB creates a Knowledge Base holding texts, titled "Документ 1", "Документ 2"…, all ready.
func (w world) addKB(name string, threshold float64, texts ...string) uuid.UUID {
	w.t.Helper()
	kbID := w.newKB(w.embID, name, threshold, 200)
	for i, text := range texts {
		w.docs[text] = w.addText(kbID, fmt.Sprintf("Документ %d", i+1), text)
	}
	return kbID
}

// newKB creates an empty Knowledge Base on the embedding Model embID.
func (w world) newKB(embID uuid.UUID, name string, threshold float64, chunkSize int) uuid.UUID {
	w.t.Helper()
	return testkit.Decode[httpapi.KnowledgeBase](w.t, w.must(http.StatusCreated, "POST", "/api/knowledge-bases", map[string]any{
		"name": name, "embedding_model_id": embID, "chunk_size": chunkSize, "chunk_overlap": 0, "separator": "paragraph", "score_threshold": threshold,
	})).Id
}

// addText adds a text Document and waits until it is ready.
func (w world) addText(kbID uuid.UUID, title, text string) uuid.UUID {
	w.t.Helper()
	d := testkit.Decode[httpapi.Document](w.t, w.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+kbID.String()+"/documents",
		map[string]any{"title": title, "text": text}))
	return w.ready(d.Id)
}

// upload uploads a file Document and waits until it is ready.
func (w world) upload(kbID uuid.UUID, name string, data []byte) uuid.UUID {
	w.t.Helper()
	res, b := w.app.Upload(w.t, w.c, "/api/knowledge-bases/"+kbID.String()+"/documents/upload", name, data)
	if res.StatusCode != http.StatusAccepted {
		w.t.Fatalf("upload %s: want 202, got %d %s", name, res.StatusCode, b)
	}
	return w.ready(testkit.Decode[httpapi.Document](w.t, b).Id)
}

func (w world) ready(id uuid.UUID) uuid.UUID {
	w.t.Helper()
	testkit.Eventually(w.t, "Document ready", func() bool {
		return testkit.Decode[httpapi.Document](w.t, w.must(http.StatusOK, "GET", "/api/documents/"+id.String(), nil)).Status == httpapi.DocumentStatusReady
	})
	return id
}

// attach makes the App answer from kbIDs with top_k.
func (w world) attach(topK int, kbIDs ...uuid.UUID) {
	w.t.Helper()
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": topK,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": kbIDs,
	})
}

func (w world) preview(q string) *http.Response {
	w.t.Helper()
	res := w.app.Open(w.t, w.c, "POST", "/api/apps/"+w.appID.String()+"/preview", map[string]string{"question": q})
	w.t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(res.Body)
		w.t.Fatalf("preview: want 200 text/event-stream, got %d %s %s", res.StatusCode, res.Header.Get("Content-Type"), b)
	}
	return res
}

// answer is a whole Preview stream, checked for shape: start, deltas, then one end (followed by
// at most one suggestions event) or error.
type answer struct {
	start       httpapi.ChatStartEvent
	deltas      string
	end         *httpapi.ChatMessageEndEvent
	err         *httpapi.ChatErrorEvent
	suggestions *httpapi.ChatSuggestionsEvent // nil without the event
}

func (w world) ask(q string) answer {
	w.t.Helper()
	return w.read(w.preview(q))
}

func (w world) read(res *http.Response) answer {
	w.t.Helper()
	evs := testkit.NewSSE(res.Body).All(w.t)
	if len(evs) < 2 || evs[0].Name != "start" {
		w.t.Fatalf("want start first and a last event, got %+v", evs)
	}
	var a answer
	a.start = testkit.Decode[httpapi.ChatStartEvent](w.t, evs[0].Data)
	if n := len(evs); n > 2 && evs[n-2].Name == "message_end" && evs[n-1].Name == "suggestions" {
		e := testkit.Decode[httpapi.ChatSuggestionsEvent](w.t, evs[n-1].Data)
		a.suggestions, evs = &e, evs[:n-1]
	}
	for _, ev := range evs[1 : len(evs)-1] {
		if ev.Name != "message" {
			w.t.Fatalf("want only message events between start and the last event, got %s", ev.Name)
		}
		a.deltas += testkit.Decode[httpapi.ChatMessageEvent](w.t, ev.Data).Text
	}
	switch last := evs[len(evs)-1]; last.Name {
	case "message_end":
		e := testkit.Decode[httpapi.ChatMessageEndEvent](w.t, last.Data)
		a.end = &e
	case "error":
		e := testkit.Decode[httpapi.ChatErrorEvent](w.t, last.Data)
		a.err = &e
	default:
		w.t.Fatalf("want message_end or error last, got %s %s", last.Name, last.Data)
	}
	return a
}

func (w world) conversation(id uuid.UUID) httpapi.Conversation {
	w.t.Helper()
	return testkit.Decode[httpapi.Conversation](w.t, w.must(http.StatusOK, "GET", "/api/conversations/"+id.String(), nil))
}

func TestPreview_StreamsACitedAnswerFromTheChunksThatPassTheThreshold(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true, payment, sign)
	const reply = "Оплата — в течение 30 банковских дней [1]."
	w.app.OpenAI.ScriptChat(reply)

	a := w.ask(question)
	if a.end == nil {
		t.Fatalf("want an end event, got error %+v", a.err)
	}
	if a.deltas != reply || a.end.Answer != reply {
		t.Errorf("want the reply streamed and repeated in end, got deltas %q end %q", a.deltas, a.end.Answer)
	}
	if a.end.MessageId != a.start.MessageId || a.end.ConversationId != a.start.ConversationId {
		t.Errorf("end must name the Message and Conversation start announced: %+v %+v", a.start, a.end)
	}
	if a.end.NoContext || a.end.Usage == nil || a.end.Usage.TotalTokens == 0 {
		t.Errorf("want context and the streamed usage, got %+v", a.end)
	}
	if len(a.end.Citations) != 1 {
		t.Fatalf("want one citation, got %+v", a.end.Citations)
	}
	c := a.end.Citations[0]
	if c.N != 1 || c.DocumentTitle != "Документ 1" || c.Text != payment || c.DocumentId != w.docs[payment] || c.KnowledgeBaseId != w.kbID || c.Score < 0.4 || c.Score > 1 {
		t.Errorf("citation should carry the payment Chunk with its title and score: %+v", c)
	}
	tr := a.end.Trace
	if tr == nil || len(tr.Chunks) != 1 || !reflect.DeepEqual(tr.Chunks[0], c) || tr.RetrievalMs < 0 || tr.GenerationMs < 0 {
		t.Errorf("the trace should hold only the Chunk above the threshold, with timing: %+v", tr)
	}

	conv := w.conversation(a.start.ConversationId)
	if !conv.Preview || conv.AppId != w.appID || len(conv.Messages) != 2 ||
		conv.Messages[0].Role != httpapi.Question || conv.Messages[0].Content != question ||
		conv.Messages[1].Id != a.end.MessageId || conv.Messages[1].Role != httpapi.Answer || conv.Messages[1].Content != reply ||
		conv.Messages[1].Interrupted || conv.Messages[1].NoContext {
		t.Errorf("the Preview Conversation should hold the question and the answer: %+v", conv)
	}

	// Only the Admin who asked sees the Conversation, and Preview needs a session.
	other := w.app.Client()
	if res, b := w.app.Call(t, other, "POST", "/api/apps/"+w.appID.String()+"/preview", map[string]string{"question": question}); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("preview without a session: want 401, got %d %s", res.StatusCode, b)
	}
}

func TestPreview_EndsWithNullUsageWhenTheModelCannotStreamIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.app.OpenAI.DisableStreamUsage()
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	a := w.ask(question)
	if a.end == nil || a.end.Usage != nil || a.end.Answer != "30 банковских дней [1]." {
		t.Errorf("want an end with null usage, got %+v %+v", a.end, a.err)
	}
}

func TestPreview_PromptKeepsTheModelToTheContextAndTheQuestionsLanguage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	w.ask(question)

	reqs := w.app.OpenAI.ChatRequests()
	if len(reqs) != 1 {
		t.Fatalf("want one chat call, got %d", len(reqs))
	}
	var req struct {
		Temperature *float64 `json:"temperature"`
		MaxTokens   *int     `json:"max_tokens"`
		Messages    []struct{ Role, Content string }
	}
	if err := json.Unmarshal(reqs[0], &req); err != nil {
		t.Fatal(err)
	}
	if req.Temperature == nil || *req.Temperature < 0.29 || *req.Temperature > 0.31 || req.MaxTokens == nil || *req.MaxTokens != 700 {
		t.Errorf("want the App's temperature and max tokens sent, got %s", reqs[0])
	}
	if n := len(req.Messages); n < 2 || req.Messages[n-1].Role != "user" || req.Messages[n-1].Content != question {
		t.Fatalf("the prompt must end with the question as the user's message: %s", reqs[0])
	}
	system := strings.ToLower(req.Messages[0].Content)
	for _, want := range []string{
		"ты — юридический ассистент компании.", // the App's own prompt
		"only from the context", "[n]", "count", "total", "language of the question",
		"[1] документ 1", strings.ToLower(payment), // the context, numbered, with titles
	} {
		if req.Messages[0].Role != "system" || !strings.Contains(system, want) {
			t.Errorf("the system message should contain %q:\n%s", want, req.Messages[0].Content)
		}
	}
}

func TestPreview_WhenNothingPassesTheThresholdRepliesWithTheNotFoundTextWithoutAChatCall(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true, payment)
	a := w.ask("Как приготовить борщ?")
	if a.end == nil || !a.end.NoContext || a.deltas != "В документах нет ответа на этот вопрос." || a.end.Answer != a.deltas ||
		len(a.end.Citations) != 0 || a.end.Usage != nil || a.end.Trace == nil || len(a.end.Trace.Chunks) != 0 {
		t.Errorf("want the not-found reply with no_context and no citations, got %q %+v %+v", a.deltas, a.end, a.err)
	}
	if n := len(w.app.OpenAI.ChatRequests()); n != 0 {
		t.Errorf("want no chat call, got %d", n)
	}
	if m := w.conversation(a.start.ConversationId).Messages; len(m) != 2 || !m[1].NoContext || m[1].Content != a.deltas {
		t.Errorf("the answer should be saved flagged no_context: %+v", m)
	}
}

func TestPreview_RetrievalDropsHitsWithoutAChunkOfAReadyDocument(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services)
	ctx := context.Background()

	// A Document that failed after its Chunks and vectors were written.
	conn, err := pgx.Connect(ctx, w.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `UPDATE documents SET status = 'failed', error = 'planted' WHERE id = $1`, w.docs[services]); err != nil {
		t.Fatal(err)
	}
	// A vector left behind with no Chunk row, matching the question exactly.
	orphan, _ := json.Marshal(map[string]any{"points": []any{map[string]any{
		"id": uuid.New(), "vector": testkit.Embed(question, testkit.EmbeddingDim),
		"payload": map[string]any{"kb_id": w.kbID, "document_id": uuid.New(), "chunk_id": uuid.New(), "enabled": true},
	}}})
	req, _ := http.NewRequest("PUT", w.app.QdrantURL+"/collections/kb_"+w.kbID.String()+"/points?wait=true", bytes.NewReader(orphan))
	req.Header.Set("Content-Type", "application/json")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("planting an orphan point: %v %+v", err, res)
	}

	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	a := w.ask(question)
	if a.end == nil || a.end.Trace == nil || len(a.end.Trace.Chunks) != 1 || a.end.Trace.Chunks[0].DocumentId != w.docs[payment] {
		t.Errorf("only the ready Document's Chunk should be retrieved, got %+v", a.end)
	}
}

func TestPreview_ClosingTheStreamCancelsTheChatRequestAndSavesThePartialAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	abandoned := w.app.OpenAI.Stall("/v1/chat/completions") // after its first delta
	w.app.OpenAI.ScriptChat("Оплата в течение 30 банковских дней [1].")

	res := w.preview(question)
	sse := testkit.NewSSE(res.Body)
	start, err := sse.Next()
	if err != nil || start.Name != "start" {
		t.Fatalf("want start, got %+v %v", start, err)
	}
	delta, err := sse.Next()
	if err != nil || delta.Name != "message" {
		t.Fatalf("want a message, got %+v %v", delta, err)
	}
	res.Body.Close()

	select {
	case path := <-abandoned:
		if path != "/v1/chat/completions" {
			t.Errorf("want the chat request cancelled, got %s", path)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the chat request was not cancelled after the stream closed")
	}
	conv := testkit.Decode[httpapi.ChatStartEvent](t, start.Data).ConversationId
	var m []httpapi.Message
	testkit.Eventually(t, "the partial answer saved", func() bool {
		m = w.conversation(conv).Messages
		return len(m) == 2
	})
	if !m[1].Interrupted || m[1].Content != testkit.Decode[httpapi.ChatMessageEvent](t, delta.Data).Text {
		t.Errorf("want the partial answer saved and flagged interrupted, got %+v", m[1])
	}
}

func TestPreview_AChatModelFailingMidAnswerEndsWithAnErrorAndSavesThePartialAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.app.OpenAI.FailStreams("the model ran out of memory")
	w.app.OpenAI.ScriptChat("Оплата в течение 30 дней [1].")
	a := w.ask(question)
	if a.err == nil || a.err.Code != "upstream_error" || !strings.Contains(a.err.Message, "out of memory") || a.err.MessageId != a.start.MessageId || a.err.RequestId == "" {
		t.Fatalf("want an upstream_error event, got %+v %+v", a.err, a.end)
	}
	if m := w.conversation(a.start.ConversationId).Messages; len(m) != 2 || !m[1].Interrupted || m[1].Content != a.deltas || a.deltas == "" {
		t.Errorf("want the partial answer saved and flagged, got %+v (deltas %q)", m, a.deltas)
	}
}

func TestPreview_KnowledgeBasesAreMergedByRankNotByRawScore(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services)
	// Scores below the first Knowledge Base's second hit, but first in its own Knowledge Base.
	const rent = "Срок оплаты аренды — один месяц."
	rentKB := w.addKB("Аренда", 0.2, rent)
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": []uuid.UUID{w.kbID, rentKB},
	})
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")

	a := w.ask(question)
	if a.end == nil || a.end.Trace == nil {
		t.Fatalf("want an end with a trace, got %+v", a.err)
	}
	var got []uuid.UUID
	for _, c := range a.end.Trace.Chunks {
		got = append(got, c.DocumentId)
	}
	byScore := a.end.Trace.Chunks
	if len(byScore) != 3 || !(byScore[0].Score > byScore[2].Score && byScore[2].Score > byScore[1].Score) {
		t.Fatalf("the fixture needs rent to score between the two contract Chunks, got %+v", byScore)
	}
	want := []uuid.UUID{w.docs[payment], w.docs[rent], w.docs[services]} // each Knowledge Base's best first, then the rest
	if !slices.Equal(got, want) {
		t.Errorf("want Chunks ordered by rank across Knowledge Bases %v, got %v", want, got)
	}
	for i, c := range a.end.Trace.Chunks {
		if c.N != i+1 {
			t.Errorf("Chunks are numbered in context order, got %+v", a.end.Trace.Chunks)
		}
	}
}

// documentIDs are the Documents a retrieved Chunk lists, in order.
func documentIDs(c httpapi.RetrievedChunk) []uuid.UUID {
	var ids []uuid.UUID
	for _, d := range c.Documents {
		ids = append(ids, d.DocumentId)
	}
	return ids
}

func chunkTexts(cs []httpapi.RetrievedChunk) []string {
	var texts []string
	for _, c := range cs {
		texts = append(texts, c.Text)
	}
	return texts
}

func TestPreview_KnowledgeBasesOnDifferentModelsShareOneCitationForAFileInBoth(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, services)
	file := []byte(payment + "\n")
	contractsDoc := w.upload(w.kbID, "оплата.txt", file)
	// A second embedding Model with another dimension and a lower threshold, holding the same file.
	w.app.OpenAI.SetEmbeddingDim("fake-embedding-small", 16)
	small := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-embedding-small", "type": "embedding"}))
	sharedKB := w.newKB(small.Id, "Общие", 0.2, 200)
	if kb := testkit.Decode[httpapi.KnowledgeBase](t, w.must(http.StatusOK, "GET", "/api/knowledge-bases/"+sharedKB.String(), nil)); kb.VectorSize != 16 {
		t.Fatalf("the fixture needs a 16-dimension Knowledge Base, got %d", kb.VectorSize)
	}
	sharedDoc := w.upload(sharedKB, "оплата.txt", file)
	const lease = "Оплата аренды производится раз в месяц." // scores 0.2..0.4 on the small Model
	w.addText(sharedKB, "Аренда", lease)
	signsKB := w.addKB("Знаки", 0.4, sign) // on the first Model again: no extra embedding of the question
	w.attach(3, w.kbID, sharedKB, signsKB)
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	before := len(w.app.OpenAI.EmbeddingRequests())

	a := w.ask(question)
	if a.end == nil || a.end.Trace == nil {
		t.Fatalf("want an end with a trace, got %+v", a.err)
	}

	var models []string
	for _, r := range w.app.OpenAI.EmbeddingRequests()[before:] {
		models = append(models, r.Model)
		if !slices.Equal(r.Inputs, []string{question}) {
			t.Errorf("want only the question embedded, got %q", r.Inputs)
		}
	}
	slices.Sort(models)
	if !slices.Equal(models, []string{"fake-embedding", "fake-embedding-small"}) {
		t.Errorf("want the question embedded once per embedding Model, got %v", models)
	}

	// Both Knowledge Bases rank the file first: it is collapsed into one Chunk, which frees the
	// third slot for lease. services and lease tie at rank 2; the older Knowledge Base goes first.
	chunks := a.end.Trace.Chunks
	if got, want := chunkTexts(chunks), []string{payment, services, lease}; !slices.Equal(got, want) {
		t.Fatalf("want Chunks %q, got %q", want, got)
	}
	first := chunks[0]
	if want := []uuid.UUID{contractsDoc, sharedDoc}; !slices.Equal(documentIDs(first), want) || first.DocumentId != contractsDoc || first.KnowledgeBaseId != w.kbID {
		t.Errorf("want the shared Chunk to list both Documents %v, the first as primary, got %v (primary %v)", want, documentIDs(first), first.DocumentId)
	}
	if kb := first.Documents[1].KnowledgeBaseId; kb != sharedKB {
		t.Errorf("want the second Document in the shared Knowledge Base, got %v", kb)
	}
	if one := chunks[1]; !slices.Equal(documentIDs(one), []uuid.UUID{one.DocumentId}) {
		t.Errorf("want a Chunk found once to list its own Document, got %v", documentIDs(one))
	}
	// lease passes only the shared Knowledge Base's own, lower threshold.
	if l := chunks[2]; l.KnowledgeBaseId != sharedKB || l.Score < 0.2 || l.Score >= 0.4 {
		t.Errorf("want lease from the shared Knowledge Base scoring 0.2..0.4, got %v %v", l.KnowledgeBaseId, l.Score)
	}
	if len(a.end.Citations) != 1 || !slices.Equal(documentIDs(a.end.Citations[0]), documentIDs(first)) || first.DocumentsTotal != 2 {
		t.Errorf("want the citation to list both Documents, got %+v", a.end.Citations)
	}
	// The chat Model sees both Documents on the entry's header line, before the text.
	reqs := w.app.OpenAI.ChatRequests()
	var req struct{ Messages []struct{ Content string } }
	if err := json.Unmarshal(reqs[len(reqs)-1], &req); err != nil {
		t.Fatal(err)
	}
	if want := "[1] Documents:\n- «оплата.txt»\n- «оплата.txt»\n" + payment + "\n"; !strings.Contains(req.Messages[0].Content, want) {
		t.Errorf("want the context entry %q, got %s", want, req.Messages[0].Content)
	}
	// The stored answer keeps the collapsed citation.
	m := w.conversation(a.start.ConversationId).Messages
	if len(m) != 2 || len(m[1].Citations) != 1 || !slices.Equal(documentIDs(m[1].Citations[0]), documentIDs(first)) {
		t.Errorf("want the saved citation to list both Documents, got %+v", m)
	}
}

func TestPreview_CopiesOfAChunkInOneKnowledgeBaseShareOneSlotAndRank(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	// Eight contracts share the payment clause, more than the first search returns (top_k × 2).
	contracts := w.newKB(w.embID, "Шаблоны", 0.4, 45) // the clause and the requisites are separate Chunks
	var copies []uuid.UUID
	for i := 1; i <= 8; i++ {
		copies = append(copies, w.addText(contracts, fmt.Sprintf("Договор %d", i), fmt.Sprintf("%s\n\nРеквизиты: ИНН 770100000%d", payment, i)))
	}
	w.addText(contracts, "Услуги", services)
	const rent = "Срок оплаты по договору аренды составляет 5 дней."
	const invoice = "Счёт выставляется после поставки."
	other := w.addKB("Аренда", 0.4, rent, invoice)
	w.attach(4, contracts, other)
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")

	a := w.ask(question)
	if a.end == nil || a.end.Trace == nil {
		t.Fatalf("want an end with a trace, got %+v", a.err)
	}
	// services is second in its Knowledge Base after the eight copies, so it ties with invoice
	// at rank 2 and, its Knowledge Base being older, goes first.
	chunks := a.end.Trace.Chunks
	if got, want := chunkTexts(chunks), []string{payment, rent, services, invoice}; !slices.Equal(got, want) {
		t.Fatalf("want Chunks %q, got %q", want, got)
	}
	// The list is cut to the best five; the total counts all eight.
	got := documentIDs(chunks[0])
	if len(got) != 5 || chunks[0].DocumentsTotal != 8 || got[0] != chunks[0].DocumentId {
		t.Errorf("want five of the eight contracts listed, its own first, and a total of 8, got %v (total %d)", got, chunks[0].DocumentsTotal)
	}
	for _, id := range got {
		if !slices.Contains(copies, id) {
			t.Errorf("want only the contracts listed, got %v", id)
		}
	}
	if len(a.end.Citations) != 1 || a.end.Citations[0].DocumentsTotal != 8 {
		t.Errorf("want one citation of eight Documents, got %+v", a.end.Citations)
	}
	// The chat Model sees each listed Document on its own line, then how many more.
	reqs := w.app.OpenAI.ChatRequests()
	var req struct{ Messages []struct{ Content string } }
	if err := json.Unmarshal(reqs[len(reqs)-1], &req); err != nil {
		t.Fatal(err)
	}
	if want := "\n- and 3 more\n" + payment + "\n"; !strings.Contains(req.Messages[0].Content, want) || strings.Count(req.Messages[0].Content, "\n- «Договор ") != 5 {
		t.Errorf("want five Documents listed then %q, got %s", want, req.Messages[0].Content)
	}
}

func TestPreview_ACollapsedChunkListsItsDocumentsBestRankedFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services) // services ranks 2nd here…
	docA := w.docs[services]
	kbB := w.addKB("Б", 0.4, services) // …and 1st here
	docB := w.docs[services]
	kbC := w.addKB("В", 0.4, services) // …and here
	docC := w.docs[services]
	w.attach(2, w.kbID, kbB, kbC)
	w.app.OpenAI.ScriptChat("10 дней [2].")

	a := w.ask(question)
	if a.end == nil || a.end.Trace == nil {
		t.Fatalf("want an end with a trace, got %+v", a.err)
	}
	if got, want := chunkTexts(a.end.Trace.Chunks), []string{payment, services}; !slices.Equal(got, want) {
		t.Fatalf("want Chunks %q, got %q", want, got)
	}
	c := a.end.Trace.Chunks[1]
	if got, want := documentIDs(c), []uuid.UUID{docB, docC, docA}; !slices.Equal(got, want) || c.DocumentId != docB || c.KnowledgeBaseId != kbB {
		t.Errorf("want Documents by rank, then by Knowledge Base age %v with B primary, got %v (primary %v)", want, got, c.DocumentId)
	}
}
