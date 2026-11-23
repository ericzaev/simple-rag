package chat_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

const (
	current = "Договор поставки с ООО Ромашка 2024: срок оплаты 30 дней."
	archive = "Договор поставки с ООО Ромашка 2023: срок оплаты 45 дней."
	rules   = "Регламент командировок: суточные 700 рублей, срок отчёта 3 дня."
)

// configure replaces the App's settings with the defaults plus extra, answering from kbIDs.
func (w world) configure(extra map[string]any, kbIDs ...uuid.UUID) httpapi.App {
	w.t.Helper()
	body := map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": kbIDs,
	}
	maps.Copy(body, extra)
	return testkit.Decode[httpapi.App](w.t, w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), body))
}

func category(name, description string, kbIDs ...uuid.UUID) map[string]any {
	return map[string]any{"name": name, "description": description, "knowledge_base_ids": kbIDs}
}

// chatRequest is what the tests read of a chat completion request.
type chatRequest struct {
	Model          string `json:"model"`
	Messages       []struct{ Role, Content string }
	ResponseFormat struct {
		Type       string `json:"type"`
		JSONSchema struct {
			Schema json.RawMessage `json:"schema"`
		} `json:"json_schema"`
	} `json:"response_format"`
}

func (r chatRequest) text() string {
	var b strings.Builder
	for _, m := range r.Messages {
		b.WriteString(m.Content + "\n")
	}
	return b.String()
}

func requests(t *testing.T, raw []json.RawMessage) []chatRequest {
	t.Helper()
	out := make([]chatRequest, len(raw))
	for i, r := range raw {
		out[i] = testkit.Decode[chatRequest](t, r)
	}
	return out
}

// previewIn asks q in the Admin's Preview, continuing the Preview Conversation conv.
func (w world) previewIn(conv uuid.UUID, q string) answer {
	w.t.Helper()
	res := w.app.Open(w.t, w.c, "POST", "/api/apps/"+w.appID.String()+"/preview", map[string]any{"question": q, "conversation_id": conv})
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		w.t.Fatalf("preview in %s: want 200, got %d", conv, res.StatusCode)
	}
	return w.read(res)
}

// logRow is the Conversation's row in the App's logs list.
func (w world) logRow(conv uuid.UUID) httpapi.LogConversationSummary {
	w.t.Helper()
	for _, l := range testkit.Decode[httpapi.LogConversationPage](w.t, w.must(http.StatusOK, "GET", "/api/apps/"+w.appID.String()+"/logs", nil)).Items {
		if l.Id == conv {
			return l
		}
	}
	w.t.Fatalf("Conversation %s is not in the logs", conv)
	return httpapi.LogConversationSummary{}
}

func (w world) log(conv uuid.UUID) httpapi.LogConversation {
	w.t.Helper()
	return testkit.Decode[httpapi.LogConversation](w.t, w.must(http.StatusOK, "GET", "/api/logs/"+conv.String(), nil))
}

func kbsOf(cs []httpapi.RetrievedChunk) []uuid.UUID {
	var out []uuid.UUID
	for _, c := range cs {
		if !slices.Contains(out, c.KnowledgeBaseId) {
			out = append(out, c.KnowledgeBaseId)
		}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func TestClassification_AFollowUpIsRewrittenIntoAStandaloneQuestionAndRoutedToItsCategory(t *testing.T) {
	t.Parallel()
	const zone = "Pacific/Kiritimati" // UTC+14: "today" there is often not the host's
	w := newWorldIn(t, []string{"TIMEZONE=" + zone}, false)
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	mini := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-chat-mini", "type": "chat", "structured_output": true})).Id
	cur, arch, regs := w.addKB("Договоры 2024", 0.1, current), w.addKB("Архив договоров", 0.1, archive), w.addKB("Регламенты", 0.1, rules)
	w.configure(map[string]any{
		"classification_model_id": mini,
		"categories": []map[string]any{
			category("Текущие договоры", "Договоры, подписанные с 2024 года", cur),
			category("Архив", "Договоры, подписанные до 2024 года", arch),
			category("Внутренние регламенты", "Командировки, отпуска и другие правила компании", regs),
		},
	}, cur, arch, regs)
	const (
		q1, q2      = "какой срок оплаты в договорах с Ромашкой за 2024?", "а за 2023?"
		standalone2 = "Какой срок оплаты в договорах с Ромашкой за 2023?"
		a1, a2      = "30 дней [1].", "45 дней [1]."
		today       = "2006-01-02"
	)

	w.app.OpenAI.ScriptJSON(`{"category":"Текущие договоры","standalone_question":"Какой срок оплаты в договорах с Ромашкой за 2024?"}`)
	w.app.OpenAI.ScriptChat(a1)
	first := w.send(w.c, uuid.Nil, q1)
	if first.end == nil || first.end.Category == nil || *first.end.Category != "Текущие договоры" ||
		!slices.Equal(kbsOf(first.end.Citations), []uuid.UUID{cur}) {
		t.Fatalf("the first question should be answered from Текущие договоры only, got %+v %+v", first.end, first.err)
	}

	w.app.OpenAI.ScriptJSON(`{"category":"Архив","standalone_question":"` + standalone2 + `"}`)
	w.app.OpenAI.ScriptChat(a2)
	embeds := len(w.app.OpenAI.EmbeddingRequests())
	second := w.send(w.c, first.start.ConversationId, q2)
	if second.end == nil {
		t.Fatalf("want an answer to the follow-up, got %+v", second.err)
	}
	if e := second.end; e.Category == nil || *e.Category != "Архив" || e.StandaloneQuestion == nil || *e.StandaloneQuestion != standalone2 ||
		len(e.Citations) != 1 || e.Citations[0].KnowledgeBaseId != arch || e.Citations[0].Text != archive {
		t.Errorf("the follow-up should switch to Архив and be answered from it, got %+v", e)
	}

	// Retrieval embedded the Standalone Question, once, and nothing else.
	if got := w.app.OpenAI.EmbeddingRequests()[embeds:]; len(got) != 1 || !slices.Equal(got[0].Inputs, []string{standalone2}) {
		t.Errorf("want one embedding of the Standalone Question, got %+v", got)
	}
	// The chat Model got the question as asked.
	chats := requests(t, w.app.OpenAI.ChatRequests())
	last := chats[len(chats)-1]
	if m := last.Messages[len(last.Messages)-1]; m.Role != "user" || m.Content != q2 || last.Model != "fake-chat" {
		t.Errorf("the chat Model should answer the original question, got %s %+v", last.Model, m)
	}
	// One Classification call per question, on the Classification Model with structured output,
	// given the Categories, today's date, the history and the question.
	cls := requests(t, w.app.OpenAI.JSONRequests())
	if len(cls) != 2 {
		t.Fatalf("want one Classification call per question, got %d", len(cls))
	}
	c := cls[1]
	if c.Model != "fake-chat-mini" || c.ResponseFormat.Type != "json_schema" {
		t.Errorf("Classification should use the Classification Model's structured output, got %s %s", c.Model, c.ResponseFormat.Type)
	}
	for _, want := range []string{time.Now().In(loc).Format(today), "Текущие договоры", "Договоры, подписанные до 2024 года", "Внутренние регламенты", q1, "30 дней.", q2} {
		if !strings.Contains(c.text(), want) {
			t.Errorf("the Classification prompt should hold %q:\n%s", want, c.text())
		}
	}
	if strings.Contains(c.text(), "[1]") {
		t.Errorf("history answers lose their citation markers:\n%s", c.text())
	}
	for _, name := range []string{`"Текущие договоры"`, `"Архив"`, `"standalone_question"`} {
		if !strings.Contains(string(c.ResponseFormat.JSONSchema.Schema), name) {
			t.Errorf("the schema should name %s: %s", name, c.ResponseFormat.JSONSchema.Schema)
		}
	}

	// The logs show the Category, the raw question and the Standalone Question.
	msgs := w.log(first.start.ConversationId).Messages
	if len(msgs) != 4 || msgs[3].Trace == nil || msgs[3].Trace.Classification == nil {
		t.Fatalf("want the follow-up's answer with its Classification in the logs, got %+v", msgs)
	}
	if cl := msgs[3].Trace.Classification; cl.Category == nil || *cl.Category != "Архив" || cl.Question != q2 || cl.StandaloneQuestion != standalone2 ||
		cl.Failed || cl.Usage == nil || cl.Usage.TotalTokens == 0 || cl.ClassificationMs < 0 {
		t.Errorf("the logged Classification: %+v", cl)
	}
	if msgs[2].Trace != nil {
		t.Errorf("questions carry no trace: %+v", msgs[2])
	}

	// The logs list names the Categories and counts Classification's tokens and time.
	row := w.logRow(first.start.ConversationId)
	if !slices.Equal(row.Categories, []string{"Текущие договоры", "Архив"}) || row.NoCategory {
		t.Errorf("the logs list should name the Categories in order of first use, got %+v", row)
	}
	var tokens, ms int
	for _, m := range []httpapi.Message{msgs[1], msgs[3]} {
		cl := m.Trace.Classification
		tokens += cl.Usage.TotalTokens // the answers' own usage is null: fake-chat has no stream_usage
		ms += cl.ClassificationMs + m.Trace.RetrievalMs + m.Trace.GenerationMs
	}
	if row.TotalTokens != tokens || row.LatencyMs == nil || *row.LatencyMs != ms/2 {
		t.Errorf("want %d tokens and %d ms mean latency, Classification included, got %d and %v", tokens, ms/2, row.TotalTokens, row.LatencyMs)
	}
}

func TestClassification_APreviewFollowUpContinuesThePreviewConversation(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	kb := w.addKB("Документы", 0.1, current, archive)
	w.configure(nil, kb)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	w.publish(true)

	w.app.OpenAI.ScriptChat("30 дней [1].", "45 дней [1].")
	first := w.ask("срок оплаты Ромашка 2024?")
	if first.end == nil || first.end.Trace.Classification != nil {
		t.Fatalf("a first Preview question without Categories is not classified, got %+v %+v", first.end, first.err)
	}
	const standalone = "срок оплаты Ромашка 2023"
	w.app.OpenAI.ScriptJSON(`{"category":null,"standalone_question":"` + standalone + `"}`)
	next := w.previewIn(first.start.ConversationId, "а за 2023?")
	if next.end == nil || next.start.ConversationId != first.start.ConversationId || next.end.Trace.Classification == nil ||
		next.end.Trace.Classification.StandaloneQuestion != standalone {
		t.Fatalf("the follow-up should continue the Preview and be rewritten, got %+v %+v", next.end, next.err)
	}
	if c := requests(t, w.app.OpenAI.JSONRequests()); len(c) != 1 || !strings.Contains(c[0].text(), "срок оплаты Ромашка 2024?") {
		t.Errorf("Classification should get the Preview's history, got %+v", c)
	}
	if conv := w.conversation(first.start.ConversationId); !conv.Preview || len(conv.Messages) != 4 {
		t.Errorf("want both turns in one Preview Conversation, got %+v", conv)
	}

	// A Preview continues only the Admin's own Preview Conversations.
	w.app.OpenAI.ScriptChat("30 дней [1].")
	theirs := w.send(member, uuid.Nil, "срок оплаты Ромашка 2024?")
	mine := w.send(w.c, uuid.Nil, "срок оплаты Ромашка 2024?")
	for _, conv := range []uuid.UUID{theirs.start.ConversationId, mine.start.ConversationId, uuid.New()} {
		res := w.app.Open(t, w.c, "POST", "/api/apps/"+w.appID.String()+"/preview", map[string]any{"question": "а за 2023?", "conversation_id": conv})
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("a Preview continuing a non-Preview or unknown Conversation: want 404, got %d", res.StatusCode)
		}
	}
	if res := w.openSend(w.c, first.start.ConversationId, "а за 2023?"); res.Body.Close() == nil && res.StatusCode != http.StatusNotFound {
		t.Errorf("chat continuing a Preview Conversation: want 404, got %d", res.StatusCode)
	}
}

func TestClassification_RunsOnlyWhenTheAppHasCategoriesOrTheConversationHasHistory(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	kb := w.addKB("Документы", 0.1, payment, rules)
	// The no-Category reply is for Apps with Categories: without any, everything is searched.
	w.configure(map[string]any{"no_category_reply": "Только про договоры."}, kb)

	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	a := w.ask(question)
	if a.end == nil || a.end.Category != nil || a.end.StandaloneQuestion != nil || a.end.Trace == nil || a.end.Trace.Classification != nil {
		t.Fatalf("no Categories and no history: no Classification, got %+v %+v", a.end, a.err)
	}
	if n := len(w.app.OpenAI.JSONRequests()); n != 0 {
		t.Errorf("no Classification call should be made, got %d", n)
	}
	if in := w.app.OpenAI.EmbeddingInputs(); in[len(in)-1] != question {
		t.Errorf("the question itself is embedded, got %q", in[len(in)-1])
	}

	// A follow-up has history, so it is classified: rewritten, and searched in every Knowledge Base.
	const standalone = "Срок оплаты по договору поставки и срок отчёта по командировкам"
	w.app.OpenAI.ScriptChat("30 банковских дней [1].", "30 дней и 3 дня [1][2].")
	first := w.send(w.c, uuid.Nil, question)
	w.app.OpenAI.ScriptJSON(`{"category":null,"standalone_question":"` + standalone + `"}`)
	next := w.send(w.c, first.start.ConversationId, "а по командировкам?")
	if next.end == nil || next.end.Category != nil || next.end.StandaloneQuestion == nil || *next.end.StandaloneQuestion != standalone {
		t.Fatalf("a follow-up should be classified and rewritten, got %+v %+v", next.end, next.err)
	}
	if n := len(w.app.OpenAI.JSONRequests()); n != 1 {
		t.Errorf("want one Classification call, for the follow-up, got %d", n)
	}
	if in := w.app.OpenAI.EmbeddingInputs(); in[len(in)-1] != standalone {
		t.Errorf("the Standalone Question is embedded, got %q", in[len(in)-1])
	}
	if got := len(next.end.Citations); got != 2 {
		t.Errorf("want both Documents cited, as all Knowledge Bases were searched, got %+v", next.end.Citations)
	}
}

func TestClassification_AnUnknownCategoryGetsTheAppsNoCategoryBehaviour(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	cur, regs := w.addKB("Договоры 2024", 0.1, current), w.addKB("Регламенты", 0.1, rules)
	// A Category whose only Knowledge Base was deleted is left out of Classification.
	gone := w.addKB("Удалённая", 0.1)
	cats := []map[string]any{
		category("Текущие договоры", "Договоры с 2024 года", cur), category("Внутренние регламенты", "Правила компании", regs),
		category("Пустая", "Её база знаний удалена", gone),
	}
	w.configure(map[string]any{"categories": cats}, cur, regs, gone)
	w.must(http.StatusNoContent, "DELETE", "/api/knowledge-bases/"+gone.String(), nil)
	cats = cats[:2]
	const standalone = "срок оплаты и срок отчёта"

	// Search all Knowledge Bases.
	w.app.OpenAI.ScriptJSON(`{"category":"Погода","standalone_question":"` + standalone + `"}`)
	w.app.OpenAI.ScriptChat("30 дней [1], 3 дня [2].")
	a := w.ask("а срок отчёта?")
	if a.end == nil || a.end.Category != nil || a.end.Trace.Classification == nil || a.end.Trace.Classification.Category != nil ||
		a.end.Trace.Classification.Failed || a.end.Trace.Classification.FixedReply {
		t.Fatalf("an unknown Category is no Category, got %+v %+v", a.end, a.err)
	}
	if c := requests(t, w.app.OpenAI.JSONRequests())[0]; strings.Contains(c.text(), "Пустая") || strings.Contains(string(c.ResponseFormat.JSONSchema.Schema), "Пустая") ||
		!strings.Contains(c.text(), "Внутренние регламенты") {
		t.Errorf("a Category with no Knowledge Base left should not be offered:\n%s", c.text())
	}
	if got := kbsOf(a.end.Trace.Chunks); len(got) != 2 {
		t.Errorf("with no Category every Knowledge Base is searched, got Chunks from %v", got)
	}
	if in := w.app.OpenAI.EmbeddingInputs(); in[len(in)-1] != standalone {
		t.Errorf("the Standalone Question is still what is embedded, got %q", in[len(in)-1])
	}

	// Reply with a fixed text: no retrieval, no answer call.
	const reply = "Я отвечаю только на вопросы о договорах и регламентах."
	w.configure(map[string]any{"categories": cats, "no_category_reply": reply}, cur, regs)
	w.app.OpenAI.ScriptJSON(`{"category":"Погода","standalone_question":"Какая погода завтра?"}`)
	chats, embeds := len(w.app.OpenAI.ChatRequests()), len(w.app.OpenAI.EmbeddingRequests())
	a = w.ask("Какая погода завтра?")
	if a.end == nil || a.deltas != reply || a.end.Answer != reply || a.end.NoContext || len(a.end.Citations) != 0 || a.end.Usage != nil ||
		a.end.Category != nil || len(a.end.Trace.Chunks) != 0 || !a.end.Trace.Classification.FixedReply {
		t.Fatalf("want the no-Category reply, flagged, got %+v %+v", a.end, a.err)
	}
	if len(w.app.OpenAI.ChatRequests()) != chats || len(w.app.OpenAI.EmbeddingRequests()) != embeds {
		t.Error("the no-Category reply needs neither an embedding nor an answer call")
	}
}

func TestClassification_WithoutStructuredOutputUsesJSONModeRetriesOnceThenFallsBackAndIsLogged(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false) // fake-chat has no structured output, and it classifies: no Classification Model is set
	cur, regs := w.addKB("Договоры 2024", 0.1, current), w.addKB("Регламенты", 0.1, rules)
	const reply = "Я отвечаю только на вопросы о договорах и регламентах."
	w.configure(map[string]any{
		"categories":        []map[string]any{category("Текущие договоры", "Договоры с 2024 года", cur), category("Внутренние регламенты", "Правила компании", regs)},
		"no_category_reply": reply,
	}, cur, regs)

	// A reply that is not JSON is asked for again.
	w.app.OpenAI.ScriptJSON("Категория: Текущие договоры", `{"category":"Текущие договоры","standalone_question":"срок оплаты Ромашка"}`)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	a := w.ask("срок оплаты Ромашка?")
	if a.end == nil || a.end.Category == nil || *a.end.Category != "Текущие договоры" || !slices.Equal(kbsOf(a.end.Citations), []uuid.UUID{cur}) {
		t.Fatalf("the retry should classify the question, got %+v %+v", a.end, a.err)
	}
	cls := requests(t, w.app.OpenAI.JSONRequests())
	if len(cls) != 2 {
		t.Fatalf("want a retry, got %d Classification calls", len(cls))
	}
	for _, c := range cls {
		if c.Model != "fake-chat" || c.ResponseFormat.Type != "json_object" || !strings.Contains(c.text(), `"standalone_question"`) {
			t.Errorf("without structured output, the App's chat Model is asked in JSON mode with the schema spelled out, got %s %s", c.Model, c.ResponseFormat.Type)
		}
	}
	if u := a.end.Trace.Classification.Usage; u == nil || u.PromptTokens != 20 {
		t.Errorf("the usage of both attempts is summed, got %+v", u)
	}

	// Two bad replies: the no-Category behaviour applies, and the logs record the failure.
	const q = "срок оплаты?"
	w.app.OpenAI.ScriptJSON("не JSON", `{"category":7,"standalone_question":"срок оплаты"}`)
	chats := len(w.app.OpenAI.ChatRequests())
	sent := w.send(w.c, uuid.Nil, q)
	if sent.end == nil || sent.end.Answer != reply || sent.end.Category != nil || sent.end.StandaloneQuestion == nil || *sent.end.StandaloneQuestion != q {
		t.Fatalf("a failed Classification gets the no-Category reply, got %+v %+v", sent.end, sent.err)
	}
	if n := len(w.app.OpenAI.JSONRequests()); n != 4 {
		t.Errorf("want exactly one retry, got %d Classification calls in all", n)
	}
	if len(w.app.OpenAI.ChatRequests()) != chats {
		t.Error("the no-Category reply makes no answer call")
	}
	msgs := w.log(sent.start.ConversationId).Messages
	if len(msgs) != 2 || msgs[1].Trace == nil || msgs[1].Trace.Classification == nil {
		t.Fatalf("want the answer with its Classification in the logs, got %+v", msgs)
	}
	cl := msgs[1].Trace.Classification
	if !cl.Failed || !cl.FixedReply || cl.Error == nil || *cl.Error == "" || cl.Category != nil || cl.Question != q || cl.StandaloneQuestion != q {
		t.Errorf("the logs should record the failed Classification and the fixed reply, got %+v", cl)
	}
	if row := w.logRow(sent.start.ConversationId); !row.NoCategory || row.NoContext || len(row.Categories) != 0 || row.TotalTokens != cl.Usage.TotalTokens {
		t.Errorf("the logs list should flag the no-Category reply and count Classification's tokens, got %+v", row)
	}
}

func TestClassification_AnOutageOfTheClassificationModelSearchesEverythingInsteadOfTheNoCategoryReply(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	cur, regs := w.addKB("Договоры 2024", 0.1, current), w.addKB("Регламенты", 0.1, rules)
	w.configure(map[string]any{
		"categories":        []map[string]any{category("Текущие договоры", "Договоры с 2024 года", cur), category("Внутренние регламенты", "Правила компании", regs)},
		"no_category_reply": "Я отвечаю только на вопросы о договорах и регламентах.",
	}, cur, regs)

	// Nothing scripted: the fake answers the Classification call with a 500.
	const q = "срок оплаты и срок отчёта"
	w.app.OpenAI.ScriptChat("30 дней [1], 3 дня [2].")
	a := w.ask(q)
	if a.end == nil || a.end.Answer != "30 дней [1], 3 дня [2]." || a.end.Category != nil {
		t.Fatalf("an outage should still get an answer from the documents, got %+v %+v", a.end, a.err)
	}
	cl := a.end.Trace.Classification
	if cl == nil || !cl.Failed || cl.FixedReply || cl.Error == nil || cl.StandaloneQuestion != q {
		t.Errorf("want a failed Classification without the fixed reply, got %+v", cl)
	}
	if got := kbsOf(a.end.Trace.Chunks); len(got) != 2 {
		t.Errorf("an outage searches every Knowledge Base, got Chunks from %v", got)
	}
	if in := w.app.OpenAI.EmbeddingInputs(); in[len(in)-1] != q {
		t.Errorf("the raw question is embedded, got %q", in[len(in)-1])
	}
	if n := len(w.app.OpenAI.JSONRequests()); n != 1 {
		t.Errorf("a failing provider is not asked again, got %d calls", n)
	}
}
