package chat_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// send asks q as the User behind c, continuing conv unless it is uuid.Nil.
func (w world) send(c *http.Client, conv uuid.UUID, q string) answer {
	w.t.Helper()
	res := w.openSend(c, conv, q)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(res.Body)
		w.t.Fatalf("send: want 200 text/event-stream, got %d %s", res.StatusCode, b)
	}
	return w.read(res)
}

func (w world) openSend(c *http.Client, conv uuid.UUID, q string) *http.Response {
	w.t.Helper()
	body := map[string]any{"question": q}
	if conv != uuid.Nil {
		body["conversation_id"] = conv
	}
	return w.app.Open(w.t, c, "POST", "/api/apps/"+w.appID.String()+"/messages", body)
}

func (w world) status(c *http.Client, method, path string, body any) (int, []byte) {
	w.t.Helper()
	res, b := w.app.Call(w.t, c, method, path, body)
	return res.StatusCode, b
}

func (w world) publish(published bool) httpapi.App {
	w.t.Helper()
	return testkit.Decode[httpapi.App](w.t, w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String()+"/published", map[string]bool{"published": published}))
}

func chatApps(w world, c *http.Client) []httpapi.ChatApp {
	w.t.Helper()
	code, b := w.status(c, "GET", "/api/chat/apps", nil)
	if code != http.StatusOK {
		w.t.Fatalf("list chat apps: %d %s", code, b)
	}
	return testkit.Decode[httpapi.ChatAppList](w.t, b).Items
}

func TestPublishedApps_MembersSeeAndChatWithOnlyPublishedAppsWhileAdminsSeeAll(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	appPath := "/api/apps/" + w.appID.String()

	if got := testkit.Decode[httpapi.App](t, w.must(http.StatusOK, "GET", appPath, nil)); got.Published {
		t.Errorf("a new App should start unpublished: %+v", got)
	}
	if got := chatApps(w, member); len(got) != 0 {
		t.Errorf("a Member should not see an unpublished App: %+v", got)
	}
	if got := chatApps(w, w.c); len(got) != 1 || got[0].Id != w.appID || got[0].Name != "Юрбот" || got[0].Published {
		t.Errorf("an Admin should see every App: %+v", got)
	}
	res := w.openSend(member, uuid.Nil, question)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("a Member chatting with an unpublished App: want 404, got %d", res.StatusCode)
	}
	if code, _ := w.status(member, "GET", appPath+"/conversations", nil); code != http.StatusNotFound {
		t.Errorf("a Member listing Conversations of an unpublished App: want 404, got %d", code)
	}
	if code, _ := w.status(member, "PUT", appPath+"/published", map[string]bool{"published": true}); code != http.StatusForbidden {
		t.Errorf("a Member publishing: want 403, got %d", code)
	}

	if !w.publish(true).Published {
		t.Error("want the App published")
	}
	if got := chatApps(w, member); len(got) != 1 || got[0].Id != w.appID || !got[0].Published {
		t.Errorf("a Member should see the Published App: %+v", got)
	}
	w.app.OpenAI.ScriptChat("30 банковских дней [1].", "Админ [1].")
	mine := w.send(member, uuid.Nil, question)
	if mine.end == nil || mine.end.Answer != "30 банковских дней [1]." {
		t.Fatalf("a Member should chat with the Published App, got %+v %+v", mine.end, mine.err)
	}
	admins := w.send(w.c, uuid.Nil, question)

	if w.publish(false).Published {
		t.Error("want the App unpublished")
	}
	if got := chatApps(w, member); len(got) != 0 {
		t.Errorf("an unpublished App should disappear for Members: %+v", got)
	}
	// The Member's own Conversation goes with it; the Admin's stays.
	for _, c := range []struct {
		who  *http.Client
		a    answer
		want [2]int
	}{{member, mine, [2]int{http.StatusNotFound, http.StatusNotFound}}, {w.c, admins, [2]int{http.StatusOK, http.StatusNoContent}}} {
		if code, b := w.status(c.who, "GET", "/api/conversations/"+c.a.start.ConversationId.String(), nil); code != c.want[0] {
			t.Errorf("reading a Conversation of the unpublished App: want %d, got %d %s", c.want[0], code, b)
		}
		if code, b := w.status(c.who, "PUT", "/api/messages/"+c.a.start.MessageId.String()+"/feedback", map[string]string{"rating": "up"}); code != c.want[1] {
			t.Errorf("rating an answer of the unpublished App: want %d, got %d %s", c.want[1], code, b)
		}
	}
	if code, _ := w.status(w.c, "PUT", "/api/apps/"+uuid.NewString()+"/published", map[string]bool{"published": true}); code != http.StatusNotFound {
		t.Errorf("publishing an unknown App: want 404, got %d", code)
	}
}

func TestConversation_ResumingSendsTheLastHistoryWindowMessagesToTheChatModel(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 2, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": []uuid.UUID{w.kbID},
	})
	w.publish(true)
	member := w.app.NewMember(t, w.c, "bob@example.com")

	q1, q2, q3 := question, "А срок оплаты по договору поставки в банковских днях?", "Срок оплаты по договору поставки можно продлить?"
	a1, a2, a3 := "30 банковских дней [1].", "Да, банковских [1].", "Об этом в договоре ничего нет."
	w.app.OpenAI.ScriptChat(a1, a2, a3)
	first := w.send(member, uuid.Nil, q1)
	if first.end == nil || first.end.Trace != nil || len(first.end.Citations) != 1 {
		t.Fatalf("want an end with a citation and no Preview trace, got %+v %+v", first.end, first.err)
	}
	conv := first.start.ConversationId
	if a := w.send(member, conv, q2); a.end == nil || a.start.ConversationId != conv {
		t.Fatalf("want the answer in the same Conversation, got %+v %+v", a.start, a.err)
	}
	if a := w.send(member, conv, q3); a.end == nil || a.end.Answer != a3 {
		t.Fatalf("want the third answer, got %+v", a.err)
	}

	type msg struct{ Role, Content string }
	var sent [][]msg
	for _, raw := range w.app.OpenAI.ChatRequests() {
		var req struct{ Messages []msg }
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, req.Messages[1:]) // after the system message
	}
	want := [][]msg{
		{{"user", q1}},
		{{"user", q1}, {"assistant", "30 банковских дней."}, {"user", q2}}, // [n] numbered another context
		{{"user", q2}, {"assistant", "Да, банковских."}, {"user", q3}},     // the last 2 Messages only
	}
	if !slices.EqualFunc(sent, want, func(a, b []msg) bool { return slices.Equal(a, b) }) {
		t.Errorf("want the history window before each question\n want %v\n got  %v", want, sent)
	}

	// Resuming: the Conversation is listed and comes back whole, answers with their citations.
	got := w.memberConversation(member, conv)
	if got.Preview || len(got.Messages) != 6 || got.Messages[0].Content != q1 || got.Messages[5].Content != a3 {
		t.Fatalf("want the six Messages in order, got %+v", got)
	}
	if c := got.Messages[1].Citations; len(c) != 1 || c[0].Text != payment || c[0].N != 1 {
		t.Errorf("the first answer should keep its citation, got %+v", c)
	}
	if len(got.Messages[0].Citations) != 0 || len(got.Messages[5].Citations) != 0 || got.Messages[1].Trace != nil {
		t.Errorf("questions and uncited answers have no citations, and Members get no trace: %+v", got.Messages)
	}

	w.app.OpenAI.ScriptChat("Ещё раз: 30 дней [1].")
	second := w.send(member, uuid.Nil, question).start.ConversationId
	page := w.listConversations(member, "?limit=1")
	if len(page.Items) != 1 || page.Items[0].Id != second || page.NextCursor == nil {
		t.Fatalf("want the newest Conversation first, with a next page, got %+v", page)
	}
	rest := w.listConversations(member, "?limit=1&cursor="+*page.NextCursor)
	if len(rest.Items) != 1 || rest.Items[0].Id != conv || rest.Items[0].FirstQuestion != q1 || rest.NextCursor != nil {
		t.Errorf("want the first Conversation on the last page, titled by its first question, got %+v", rest)
	}
	w.app.OpenAI.ScriptChat("Снова 30 дней.")
	w.send(member, conv, q1)
	if got := w.listConversations(member, "").Items; len(got) != 2 || got[0].Id != conv || got[1].Id != second {
		t.Errorf("resuming a Conversation should move it to the top, got %+v", got)
	}
	if code, b := w.status(member, "GET", "/api/apps/"+w.appID.String()+"/conversations?cursor="+uuid.NewString(), nil); code != http.StatusUnprocessableEntity || !strings.Contains(string(b), `"cursor"`) {
		t.Errorf("a cursor this list did not hand out: want 422 on cursor, got %d %s", code, b)
	}
}

func (w world) memberConversation(c *http.Client, id uuid.UUID) httpapi.Conversation {
	w.t.Helper()
	code, b := w.status(c, "GET", "/api/conversations/"+id.String(), nil)
	if code != http.StatusOK {
		w.t.Fatalf("get conversation: %d %s", code, b)
	}
	return testkit.Decode[httpapi.Conversation](w.t, b)
}

func (w world) listConversations(c *http.Client, query string) httpapi.ConversationPage {
	w.t.Helper()
	code, b := w.status(c, "GET", "/api/apps/"+w.appID.String()+"/conversations"+query, nil)
	if code != http.StatusOK {
		w.t.Fatalf("list conversations: %d %s", code, b)
	}
	return testkit.Decode[httpapi.ConversationPage](w.t, b)
}

func TestConversation_OtherUsersConversationsAreNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.publish(true)
	alice := w.app.NewMember(t, w.c, "alice@example.com")
	bob := w.app.NewMember(t, w.c, "bob@example.com")
	w.app.OpenAI.ScriptChat("30 банковских дней [1].", "Превью [1].")
	a := w.send(alice, uuid.Nil, question)
	preview := w.ask(question).start.ConversationId
	conv, answerID := a.start.ConversationId, a.start.MessageId

	for _, c := range []struct {
		name string
		who  *http.Client
	}{{"another Member", bob}, {"an Admin", w.c}} {
		if code, b := w.status(c.who, "GET", "/api/conversations/"+conv.String(), nil); code != http.StatusNotFound {
			t.Errorf("%s reading it: want 404, got %d %s", c.name, code, b)
		}
		res := w.openSend(c.who, conv, question)
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s continuing it: want 404, got %d", c.name, res.StatusCode)
		}
		if code, b := w.status(c.who, "PUT", "/api/messages/"+answerID.String()+"/feedback", map[string]string{"rating": "down"}); code != http.StatusNotFound {
			t.Errorf("%s rating its answer: want 404, got %d %s", c.name, code, b)
		}
		if got := w.listConversations(c.who, ""); len(got.Items) != 0 {
			t.Errorf("%s should list none of Alice's Conversations: %+v", c.name, got)
		}
	}
	res := w.openSend(w.c, preview, question)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("a Preview Conversation cannot be continued as a chat: want 404, got %d", res.StatusCode)
	}
	if got := w.memberConversation(alice, conv); len(got.Messages) != 2 || got.Messages[1].Feedback != nil {
		t.Errorf("Alice's Conversation should be untouched: %+v", got)
	}
}

func TestFeedback_UserRatesAnAnswerAndChangesTheRating(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.publish(true)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	a := w.send(member, uuid.Nil, question)
	feedback := func(id uuid.UUID, rating string) (int, []byte) {
		return w.status(member, "PUT", "/api/messages/"+id.String()+"/feedback", map[string]string{"rating": rating})
	}

	for _, rating := range []httpapi.Feedback{httpapi.Up, httpapi.Down} {
		if code, b := feedback(a.start.MessageId, string(rating)); code != http.StatusNoContent {
			t.Fatalf("rating %s: want 204, got %d %s", rating, code, b)
		}
		m := w.memberConversation(member, a.start.ConversationId).Messages
		if m[1].Feedback == nil || *m[1].Feedback != rating || m[0].Feedback != nil {
			t.Errorf("want the answer rated %s, got %+v", rating, m)
		}
	}
	w.app.OpenAI.ScriptChat("Превью [1].")
	if code, b := w.status(w.c, "PUT", "/api/messages/"+w.ask(question).start.MessageId.String()+"/feedback", map[string]string{"rating": "up"}); code != http.StatusNotFound {
		t.Errorf("rating a Preview answer: want 404, got %d %s", code, b)
	}
	question := w.memberConversation(member, a.start.ConversationId).Messages[0].Id
	if code, b := feedback(question, "up"); code != http.StatusNotFound {
		t.Errorf("rating a question: want 404, got %d %s", code, b)
	}
	if code, b := feedback(a.start.MessageId, "meh"); code != http.StatusUnprocessableEntity {
		t.Errorf("an unknown rating: want 422, got %d %s", code, b)
	}
}

func TestLogs_AdminBrowsesConversationsWithTraceUsageFeedbackAndNoContextButNoPreview(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true, payment)
	w.publish(true)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	const reply = "30 банковских дней [1]."
	w.app.OpenAI.ScriptChat("Превью [1].", reply, "Ещё раз [1].")
	preview := w.ask(question).start.ConversationId

	a := w.send(member, uuid.Nil, question)
	conv := a.start.ConversationId
	notFound := w.send(member, conv, "Как приготовить борщ?")
	if notFound.end == nil || !notFound.end.NoContext {
		t.Fatalf("want a no-context answer, got %+v %+v", notFound.end, notFound.err)
	}
	if code, b := w.status(member, "PUT", "/api/messages/"+a.start.MessageId.String()+"/feedback", map[string]string{"rating": "down"}); code != http.StatusNoContent {
		t.Fatalf("feedback: %d %s", code, b)
	}
	newer := w.send(member, uuid.Nil, question).start.ConversationId

	logs := "/api/apps/" + w.appID.String() + "/logs"
	if code, _ := w.status(member, "GET", logs, nil); code != http.StatusForbidden {
		t.Errorf("a Member reading logs: want 403, got %d", code)
	}
	page := testkit.Decode[httpapi.LogConversationPage](t, w.must(http.StatusOK, "GET", logs+"?limit=1", nil))
	if len(page.Items) != 1 || page.Items[0].Id != newer || page.NextCursor == nil {
		t.Fatalf("want the newest Conversation first, with a next page, got %+v", page)
	}
	rest := testkit.Decode[httpapi.LogConversationPage](t, w.must(http.StatusOK, "GET", logs+"?limit=1&cursor="+*page.NextCursor, nil))
	if len(rest.Items) != 1 || rest.NextCursor != nil {
		t.Fatalf("want one more Conversation and no Preview, got %+v", rest)
	}
	s := rest.Items[0]
	if s.Id != conv || deref(s.UserEmail) != "bob@example.com" || s.FirstQuestion != question || s.MessageCount != 4 ||
		s.FeedbackUp != 0 || s.FeedbackDown != 1 || !s.NoContext || s.TotalTokens != a.end.Usage.TotalTokens {
		t.Errorf("the summary should count Messages, Feedback, tokens and the no-context flag: %+v", s)
	}

	log := testkit.Decode[httpapi.LogConversation](t, w.must(http.StatusOK, "GET", "/api/logs/"+conv.String(), nil))
	if log.AppId != w.appID || deref(log.UserEmail) != "bob@example.com" || len(log.Messages) != 4 {
		t.Fatalf("want the four Messages of Bob's Conversation, got %+v", log)
	}
	ans := log.Messages[1]
	if ans.Content != reply || ans.Feedback == nil || *ans.Feedback != httpapi.Down || ans.NoContext ||
		ans.Usage == nil || *ans.Usage != *a.end.Usage || ans.Trace == nil || len(ans.Trace.Chunks) != 1 ||
		ans.Trace.Chunks[0].Text != payment || ans.Trace.Chunks[0].Score < 0.4 || ans.Trace.RetrievalMs < 0 || len(ans.Citations) != 1 {
		t.Fatalf("the answer should carry its Chunks, usage, timing and Feedback: %+v", ans)
	}
	nc := log.Messages[3]
	if !nc.NoContext || nc.Usage != nil || nc.Trace == nil || len(nc.Trace.Chunks) != 0 || nc.Trace.GenerationMs != 0 {
		t.Fatalf("the not-found answer should be flagged, with no Chunks and no usage: %+v", nc)
	}
	if total := log.Messages[1].Trace.RetrievalMs + log.Messages[1].Trace.GenerationMs + nc.Trace.RetrievalMs; s.LatencyMs == nil || *s.LatencyMs != total/2 {
		t.Errorf("latency_ms should be the mean answer time %d, got %v", total/2, s.LatencyMs)
	}
	if code, b := w.status(w.c, "GET", "/api/logs/"+preview.String(), nil); code != http.StatusNotFound {
		t.Errorf("a Preview Conversation is not in the logs: want 404, got %d %s", code, b)
	}
	if code, _ := w.status(w.c, "GET", "/api/apps/"+uuid.NewString()+"/logs", nil); code != http.StatusNotFound {
		t.Errorf("logs of an unknown App: want 404, got %d", code)
	}
}

func TestConversation_AnAnswerSavedLateKeepsItsPlaceBeforeTheNextQuestion(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.publish(true)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	abandoned := w.app.OpenAI.Stall("/v1/chat/completions") // after its first delta
	w.app.OpenAI.ScriptChat("Оплата в течение 30 банковских дней [1].")

	// The first answer is still streaming when the next question is asked and answered.
	res := w.openSend(member, uuid.Nil, question)
	sse := testkit.NewSSE(res.Body)
	start, err := sse.Next()
	if err != nil || start.Name != "start" {
		t.Fatalf("want start, got %+v %v", start, err)
	}
	if ev, err := sse.Next(); err != nil || ev.Name != "message" {
		t.Fatalf("want a message, got %+v %v", ev, err)
	}
	conv := testkit.Decode[httpapi.ChatStartEvent](t, start.Data).ConversationId
	next := w.send(member, conv, "Как приготовить борщ?") // not found: no chat call, so no stall
	res.Body.Close()
	<-abandoned

	var m []httpapi.Message
	testkit.Eventually(t, "the first answer saved", func() bool {
		m = w.memberConversation(member, conv).Messages
		return len(m) == 4
	})
	if m[0].Content != question || !m[1].Interrupted || m[2].Content != "Как приготовить борщ?" || m[3].Id != next.start.MessageId {
		t.Errorf("want question, its interrupted answer, then the next question and answer; got %+v", m)
	}
}

func TestConversation_HistoryAlternatesFromAQuestionAndSkipsUnansweredQuestions(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 3, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": []uuid.UUID{w.kbID},
	})
	w.publish(true)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	q1, q2, q3, q4 := question, "Срок оплаты по договору поставки в банковских днях?", "А срок оплаты по договору поставки точно 30?", "Срок оплаты по договору поставки с какого дня?"

	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	conv := w.send(member, uuid.Nil, q1).start.ConversationId
	// Nothing scripted: the chat Model fails before its first token, leaving an empty interrupted answer.
	if a := w.send(member, conv, q2); a.err == nil || a.deltas != "" {
		t.Fatalf("want the answer to fail empty, got %+v %q", a.end, a.deltas)
	}
	w.app.OpenAI.ScriptChat("Да, 30 [1].", "С подписания [1].")
	w.send(member, conv, q3)
	w.send(member, conv, q4)

	type msg struct{ Role, Content string }
	var sent [][]msg
	for _, raw := range w.app.OpenAI.ChatRequests() {
		var req struct{ Messages []msg }
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, req.Messages[1:])
	}
	want := [][]msg{
		{{"user", q1}},
		{{"user", q1}, {"assistant", "30 банковских дней."}, {"user", q2}},
		{{"user", q3}}, // window A1 Q2 A2: A1 lost its question, A2 is empty
		{{"user", q3}, {"assistant", "Да, 30."}, {"user", q4}}, // window A2 Q3 A3: A2 is cut off from Q2
	}
	if !slices.EqualFunc(sent, want, func(a, b []msg) bool { return slices.Equal(a, b) }) {
		t.Errorf("want alternating history from a question\n want %v\n got  %v", want, sent)
	}
}
