package chat_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

const answered = "Оплата — в течение 30 банковских дней [1]."

// offered is the stream's Suggested Questions; nil without a suggestions event.
func (a answer) offered() []string {
	if a.suggestions == nil {
		return nil
	}
	return a.suggestions.Suggestions
}

func TestSuggestedQuestions_AfterMessageEndTheyArriveAsTheLastEventAndStayOnTheMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true, payment, services)

	// Off by default: no call, no event, nothing in the trace.
	if a := testkit.Decode[httpapi.App](t, w.must(http.StatusOK, "GET", "/api/apps/"+w.appID.String(), nil)); a.SuggestedQuestions {
		t.Fatal("Suggested Questions should be off by default")
	}
	w.app.OpenAI.ScriptChat(answered)
	if off := w.ask(question); off.end == nil || off.suggestions != nil || off.end.Trace.Suggestions != nil || len(w.app.OpenAI.JSONRequests()) != 0 {
		t.Fatalf("with the setting off, no Suggested Questions call: got %+v, %d JSON calls", off, len(w.app.OpenAI.JSONRequests()))
	}

	mini := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-chat-mini", "type": "chat", "structured_output": true})).Id
	if a := w.configure(map[string]any{"suggested_questions": true, "classification_model_id": mini}, w.kbID); !a.SuggestedQuestions {
		t.Fatalf("the whole-App PUT should turn Suggested Questions on, got %+v", a)
	}
	const delay = 300 * time.Millisecond
	w.app.OpenAI.DelayJSON(delay)
	suggested := []string{"Какой срок оплаты по договору услуг?", "Что будет при просрочке оплаты?"}
	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":["Какой срок оплаты по договору услуг?","Что будет при просрочке оплаты?"]}`)
	a := w.send(w.c, uuid.Nil, question)
	if a.end == nil || a.end.Answer != answered || !slices.Equal(a.offered(), suggested) || a.suggestions.Trace != nil {
		t.Fatalf("want message_end, then a suggestions event (no trace outside the Preview), got %+v", a)
	}

	// One call, on the Classification Model's structured output, with the question, the answer and
	// the retrieved Chunks, asking for the question's language.
	cls := requests(t, w.app.OpenAI.JSONRequests())
	if len(cls) != 1 {
		t.Fatalf("want one Suggested Questions call, got %d", len(cls))
	}
	c := cls[0]
	if c.Model != "fake-chat-mini" || c.ResponseFormat.Type != "json_schema" || !strings.Contains(string(c.ResponseFormat.JSONSchema.Schema), `"questions"`) {
		t.Errorf("the call should use the Classification Model's structured output, got %s %s %s", c.Model, c.ResponseFormat.Type, c.ResponseFormat.JSONSchema.Schema)
	}
	for _, want := range []string{"Question: " + question, "Оплата — в течение 30 банковских дней.", payment, "language of the question"} {
		if !strings.Contains(c.text(), want) {
			t.Errorf("the Suggested Questions prompt should hold %q:\n%s", want, c.text())
		}
	}

	// A reloaded Conversation has them on its answer.
	raw := w.must(http.StatusOK, "GET", "/api/conversations/"+a.start.ConversationId.String(), nil)
	conv := testkit.Decode[httpapi.Conversation](t, raw)
	if len(conv.Messages) != 2 || len(conv.Messages[0].Suggestions) != 0 || !slices.Equal(conv.Messages[1].Suggestions, suggested) ||
		strings.Contains(string(raw), `"suggestions":null`) {
		t.Errorf("the answer Message should keep its Suggested Questions, the question none: %s", raw)
	}

	// The logs show them with the call's time and tokens, both counted in the totals.
	m := w.log(a.start.ConversationId).Messages[1]
	if m.Trace == nil || m.Trace.Suggestions == nil || m.Usage == nil {
		t.Fatalf("want the answer's trace with its Suggested Questions in the logs, got %+v", m)
	}
	s := m.Trace.Suggestions
	if !slices.Equal(s.Questions, suggested) || !slices.Equal(m.Suggestions, suggested) || s.Failed || s.Error != nil ||
		s.Usage == nil || s.Usage.TotalTokens == 0 || s.SuggestionsMs < int(delay.Milliseconds()) {
		t.Errorf("the logged Suggested Questions: %+v", s)
	}
	row := w.logRow(a.start.ConversationId)
	if want := m.Usage.TotalTokens + s.Usage.TotalTokens; row.TotalTokens != want {
		t.Errorf("total_tokens should include the call: want %d, got %d", want, row.TotalTokens)
	}
	if want := m.Trace.RetrievalMs + m.Trace.GenerationMs + s.SuggestionsMs; row.LatencyMs == nil || *row.LatencyMs != want {
		t.Errorf("latency_ms should include the call: want %d, got %v", want, row.LatencyMs)
	}

	// The Preview gets the call's trace with the event; message_end came before it ran.
	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":["Какой срок оплаты по договору услуг?"]}`)
	p := w.ask(question)
	if p.end == nil || p.end.Trace.Suggestions != nil || !slices.Equal(p.offered(), suggested[:1]) {
		t.Fatalf("want the Preview's message_end without Suggested Questions, then the event, got %+v", p)
	}
	if tr := p.suggestions.Trace; tr == nil || !slices.Equal(tr.Questions, suggested[:1]) || tr.Usage == nil || tr.SuggestionsMs < int(delay.Milliseconds()) {
		t.Errorf("the Preview's suggestions event should carry the call's trace, got %+v", tr)
	}
}

func TestSuggestedQuestions_TheReplyIsCleanedAndCheckedAndWithoutStructuredOutputJSONModeIsUsed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment) // fake-chat has no structured output, and with no Classification Model it suggests
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	long := strings.Repeat("очень ", 40) + "длинный вопрос?"

	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":["   ", "1. Какой срок   оплаты по договору услуг? [1]\n", "какой срок оплаты по договору УСЛУГ", "` + long + `",
		"какой срок оплаты по  договору поставки", "2) «Что будет при просрочке?»", "- \"Можно ли оплатить частями?\"", "Кто подписывает акт?"]}`)
	a := w.ask(question)
	want := []string{"Какой срок оплаты по договору услуг?", "Что будет при просрочке?", "Можно ли оплатить частями?"}
	if a.end == nil || !slices.Equal(a.offered(), want) || a.suggestions.Trace == nil || !slices.Equal(a.suggestions.Trace.Questions, want) {
		t.Fatalf("list markers, quotes and citations should be stripped; blank, repeated (the question included) and overlong items dropped; 3 kept: want %q, got %+v", want, a.suggestions)
	}
	cls := requests(t, w.app.OpenAI.JSONRequests())
	if len(cls) != 1 || cls[0].Model != "fake-chat" || cls[0].ResponseFormat.Type != "json_object" || !strings.Contains(cls[0].text(), `"questions"`) {
		t.Errorf("without structured output, the chat Model is asked in JSON mode with the schema spelled out, got %+v", cls)
	}

	// An Image marker never reaches a button; quotes stay when they also appear inside; a list
	// marker inside the quotes goes too.
	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":["Что значит знак ![](image:0198c1a2-7b3c-7d4e-8f90-a1b2c3d4e5f6)?", "«Аванс» или «постоплата»", "\"1. Как оплатить частями?\""]}`)
	want = []string{"«Аванс» или «постоплата»", "Как оплатить частями?"}
	if a := w.ask(question); a.end == nil || !slices.Equal(a.offered(), want) {
		t.Errorf("want %q, got %+v", want, a.suggestions)
	}

	// Nothing left after the checks: the Preview's event is empty and not failed, and member chat gets none.
	const none = `{"questions":["", "* ` + question + `", "* Какой срок оплаты по договору поставки"]}`
	w.app.OpenAI.ScriptChat(answered, answered)
	w.app.OpenAI.ScriptJSON(none, none)
	if p := w.ask(question); p.end == nil || p.suggestions == nil || len(p.offered()) != 0 || p.suggestions.Trace == nil || p.suggestions.Trace.Failed {
		t.Errorf("want the Preview's event with no Suggested Questions, got %+v", p.suggestions)
	}
	if s := w.send(w.c, uuid.Nil, question); s.end == nil || s.suggestions != nil {
		t.Errorf("want no suggestions event in chat when none is left, got %+v", s.suggestions)
	}
}

func TestSuggestedQuestions_AFollowUpIsSuggestedForItsStandaloneQuestion(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services)
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":[]}`)
	first := w.send(w.c, uuid.Nil, question)

	// The follow-up is classified, as it has history: the call gets its Standalone Question, and a
	// suggestion repeating that is dropped.
	const standalone = "Какой срок оплаты по договору услуг?"
	w.app.OpenAI.ScriptJSON(`{"category":null,"standalone_question":"`+standalone+`"}`,
		`{"questions":["какой срок оплаты по договору услуг", "Когда подписывается акт?"]}`)
	w.app.OpenAI.ScriptChat("10 дней после акта [1].")
	next := w.send(w.c, first.start.ConversationId, "а по договору услуг?")
	if next.end == nil || !slices.Equal(next.offered(), []string{"Когда подписывается акт?"}) {
		t.Fatalf("a repeat of the Standalone Question should be dropped, got %+v", next)
	}
	cls := requests(t, w.app.OpenAI.JSONRequests())
	if len(cls) != 3 || !strings.Contains(cls[2].text(), "Question: "+standalone) {
		t.Errorf("the Suggested Questions call should get the Standalone Question, got %+v", cls)
	}
}

func TestSuggestedQuestions_AFailedOrUnparseableCallOffersNoneAndLeavesTheAnswerIntact(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	for _, tc := range []struct {
		name   string
		script []string
		spent  bool // the reply came, so its tokens count
	}{
		{"not JSON", []string{"1. Какой срок оплаты по договору услуг?"}, true},
		{"not the schema", []string{`{"questions":"Какой срок оплаты по договору услуг?"}`}, true},
		{"an outage", nil, false}, // nothing scripted: the fake answers 500
	} {
		w.app.OpenAI.ScriptChat(answered)
		w.app.OpenAI.ScriptJSON(tc.script...)
		before := len(w.app.OpenAI.JSONRequests())
		a := w.send(w.c, uuid.Nil, question)
		if a.end == nil || a.end.Answer != answered || a.suggestions != nil {
			t.Fatalf("%s: want the answer intact without suggestions, got %+v", tc.name, a)
		}
		if n := len(w.app.OpenAI.JSONRequests()) - before; n != 1 {
			t.Errorf("%s: want one call and no retry, got %d", tc.name, n)
		}
		m := w.log(a.start.ConversationId).Messages[1]
		if m.Content != answered || m.Interrupted || len(m.Suggestions) != 0 || m.Trace == nil || m.Trace.Suggestions == nil {
			t.Fatalf("%s: want the answer saved whole, with the call in its trace, got %+v", tc.name, m)
		}
		if s := m.Trace.Suggestions; !s.Failed || s.Error == nil || *s.Error == "" || len(s.Questions) != 0 || (s.Usage != nil) != tc.spent {
			t.Errorf("%s: the logs should record the failure, got %+v", tc.name, s)
		}
	}
}

func TestSuggestedQuestions_LeavingDuringTheCallStillStoresThemOnTheCompleteAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	w.app.OpenAI.DelayJSON(time.Second) // the call is still running when the client goes
	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":["Какой срок оплаты по договору услуг?"]}`)
	suggested := []string{"Какой срок оплаты по договору услуг?"}

	res := w.openSend(w.c, uuid.Nil, question)
	sse := testkit.NewSSE(res.Body)
	var start httpapi.ChatStartEvent
	for {
		ev, err := sse.Next()
		if err != nil {
			t.Fatalf("the stream ended before message_end: %v", err)
		}
		if ev.Name == "start" {
			start = testkit.Decode[httpapi.ChatStartEvent](t, ev.Data)
		}
		if ev.Name == "message_end" {
			break
		}
	}
	testkit.Eventually(t, "the Suggested Questions call started", func() bool { return len(w.app.OpenAI.JSONRequests()) == 1 })
	res.Body.Close() // the User asks the next question, or reloads, while the call runs

	var m httpapi.Message
	testkit.Eventually(t, "the call stored", func() bool {
		m = w.log(start.ConversationId).Messages[1]
		return m.Trace != nil && m.Trace.Suggestions != nil
	})
	s := m.Trace.Suggestions
	if m.Content != answered || m.Interrupted || !slices.Equal(m.Suggestions, suggested) || s.Failed || s.Usage == nil {
		t.Errorf("the answer should stay complete and get its Suggested Questions, not a failure, got %+v %+v", m, s)
	}
	if got := w.conversation(start.ConversationId).Messages[1].Suggestions; !slices.Equal(got, suggested) {
		t.Errorf("a reload should return them, got %q", got)
	}
	if row := w.logRow(start.ConversationId); row.TotalTokens != s.Usage.TotalTokens { // fake-chat reports no usage of its own
		t.Errorf("the call's tokens should count in the logs: want %d, got %d", s.Usage.TotalTokens, row.TotalTokens)
	}
}

func TestSuggestedQuestions_NoneWhenTheAnswerCouldNotBeSaved(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	conn, err := pgx.Connect(t.Context(), w.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), `ALTER TABLE messages ADD CONSTRAINT planted CHECK (role <> 'answer') NOT VALID`); err != nil {
		t.Fatal(err)
	}

	w.app.OpenAI.ScriptChat(answered)
	if a := w.ask(question); a.end == nil || a.suggestions != nil || len(w.app.OpenAI.JSONRequests()) != 0 {
		t.Errorf("an answer that was not saved gets no Suggested Questions call, got %+v, %d JSON calls", a, len(w.app.OpenAI.JSONRequests()))
	}
}

func TestSuggestedQuestions_NoneAfterAFixedReplyOrAnAnswerThatStoppedEarly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)

	// The not-found reply.
	a := w.ask("Какая погода завтра в Москве?")
	if a.end == nil || !a.end.NoContext || a.suggestions != nil || len(w.app.OpenAI.JSONRequests()) != 0 {
		t.Fatalf("the not-found reply gets no Suggested Questions, got %+v", a)
	}

	// The no-Category reply.
	const reply = "Я отвечаю только на вопросы о договорах."
	w.configure(map[string]any{
		"suggested_questions": true, "no_category_reply": reply,
		"categories": []map[string]any{category("Договоры", "Сроки и условия договоров", w.kbID)},
	}, w.kbID)
	w.app.OpenAI.ScriptJSON(`{"category":null,"standalone_question":"Какая погода завтра?"}`)
	a = w.ask("Какая погода завтра?")
	if a.end == nil || a.end.Answer != reply || a.suggestions != nil {
		t.Fatalf("the no-Category reply gets no Suggested Questions, got %+v", a)
	}
	if n := len(w.app.OpenAI.JSONRequests()); n != 1 {
		t.Errorf("only Classification should be called, got %d JSON calls", n)
	}

	// An answer the chat Model cut off.
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	w.app.OpenAI.FailStreams("overloaded")
	w.app.OpenAI.ScriptChat(answered)
	a = w.ask(question)
	if a.err == nil || a.suggestions != nil || len(w.app.OpenAI.JSONRequests()) != 1 {
		t.Errorf("an interrupted answer gets no Suggested Questions, got %+v", a)
	}
	if m := w.conversation(a.start.ConversationId).Messages[1]; !m.Interrupted || len(m.Suggestions) != 0 {
		t.Errorf("want the partial answer saved without Suggested Questions, got %+v", m)
	}
}

func TestChatAPI_SuggestedQuestionsArriveInTheStreamAndOnTheEndUsersConversation(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.configure(map[string]any{"suggested_questions": true}, w.kbID)
	c, _ := w.appKey(w.appID)
	suggested := []string{"Какой срок оплаты по договору услуг?"}

	w.app.OpenAI.ScriptChat(answered)
	w.app.OpenAI.ScriptJSON(`{"questions":["Какой срок оплаты по договору услуг?"]}`)
	a := w.apiSend(c, "alice", uuid.Nil, question, nil)
	if a.end == nil || !slices.Equal(a.offered(), suggested) || a.suggestions.Trace != nil {
		t.Fatalf("the /v1 stream should end with the suggestions event, got %+v", a)
	}
	conv := testkit.Decode[httpapi.Conversation](t, mustCall(t, w, c, "GET",
		"/v1/apps/"+w.appID.String()+"/conversations/"+a.start.ConversationId.String()+"?end_user=alice"))
	if len(conv.Messages) != 2 || !slices.Equal(conv.Messages[1].Suggestions, suggested) || conv.Messages[1].Trace != nil {
		t.Errorf("the End User's Conversation should return the answer's Suggested Questions, got %+v", conv.Messages)
	}
}
