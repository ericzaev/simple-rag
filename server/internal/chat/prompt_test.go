package chat_test

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// promptRules is the fixed rules block the server adds to every system message.
const promptRules = `Rules:
- Answer only from the context below. Do not use outside knowledge.
- Cite the context entries you used as [n], with their numbers, e.g. [1] or [1, 3].
- If the context does not contain the answer, say so plainly.
- Images in the context appear as markers like ![](image:<id>). When an image shows what the answer is about, copy its marker exactly, on its own line, where it belongs in the answer. Never make up or change a marker.
- Never count, total or otherwise aggregate across documents: you see only a few fragments, so such a number would be wrong. If asked to, say that you cannot.
- Answer in the language of the question.`

// withPrompt sets the App's system prompt, keeping newWorld's other settings, and answers from kbIDs.
func (w world) withPrompt(prompt string, extra map[string]any, kbIDs ...uuid.UUID) {
	w.t.Helper()
	body := map[string]any{"system_prompt": prompt}
	maps.Copy(body, extra)
	w.configure(body, kbIDs...)
}

// sent is the last chat call's messages.
func (w world) sent() chatRequest {
	w.t.Helper()
	reqs := requests(w.t, w.app.OpenAI.ChatRequests())
	if len(reqs) == 0 {
		w.t.Fatal("want a chat call, got none")
	}
	return reqs[len(reqs)-1]
}

func TestSystemPrompt_WithoutTemplateSyntaxIsSentExactlyAsBeforeAndShownInThePreviewTrace(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	a := w.ask(question)

	want := "Ты — юридический ассистент компании.\n\n" + promptRules + "\n\nContext:\n\n[1] Документ 1\n" + payment + "\n"
	if got := w.sent().Messages[0]; got.Role != "system" || got.Content != want {
		t.Errorf("system message:\nwant %q\ngot  %q", want, got.Content)
	}
	if a.end == nil || a.end.Trace == nil || a.end.Trace.SystemMessage == nil || *a.end.Trace.SystemMessage != want {
		t.Errorf("the Preview trace should show the system message, got %+v %+v", a.end, a.err)
	}
}

func TestSystemPrompt_TheDifyExampleLaysOutTheChunksAndOnlyTheRulesFollow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services)
	w.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+w.kbID.String()+"/metadata-fields", map[string]any{"key": "link", "label": "Ссылка", "type": "text"})
	w.must(http.StatusOK, "PATCH", "/api/documents/"+w.docs[payment].String(), map[string]any{"metadata": map[string]any{"link": "https://example.org/supply"}})
	// Kazlogistics.yml's jinja2_text, in text/template.
	w.withPrompt(`{{ range .Chunks }}
###### [{{ .N }}] [{{ default "Без названия" .Title }}]({{ default "#" .Meta.link }})
{{ .Text }}
---
{{ else }}
По вашему запросу ничего не найдено.
{{ end }}`, nil, w.kbID)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	a := w.ask(question)
	if a.end == nil || len(a.end.Trace.Chunks) != 2 {
		t.Fatalf("want an answer from both Chunks, got %+v %+v", a.end, a.err)
	}

	var want strings.Builder
	for _, c := range a.end.Trace.Chunks {
		link := "#"
		if c.DocumentId == w.docs[payment] {
			link = "https://example.org/supply"
		}
		fmt.Fprintf(&want, "\n###### [%d] [%s](%s)\n%s\n---\n", c.N, c.DocumentTitle, link, c.Text)
	}
	want.WriteString("\n\n" + promptRules) // the rules alone follow
	if got := w.sent().Messages[0].Content; got != want.String() {
		t.Errorf("system message:\nwant %q\ngot  %q", want.String(), got)
	}
	if got := w.sent().Messages[0].Content; strings.Count(got, payment) != 1 || strings.Contains(got, "Context:") || strings.Contains(got, "ничего не найдено") {
		t.Errorf("the Chunks go in once, as the template laid them out:\n%s", got)
	}
}

func TestSystemPrompt_ContextGoesWhereTheTemplatePutsItAndAQuestionIsNeverParsed(t *testing.T) {
	t.Parallel()
	const zone = "Pacific/Kiritimati"
	w := newWorldIn(t, []string{"TIMEZONE=" + zone}, false, payment)
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	w.withPrompt("Сегодня {{ .Date }}.\n{{ .Context }}\nВопрос: «{{ .Question }}»", nil, w.kbID)
	q := question + " {{ .Date }} {{ range .Chunks }}"
	w.app.OpenAI.ScriptChat("30 дней [1].")
	if a := w.ask(q); a.end == nil {
		t.Fatalf("want an answer, got %+v", a.err)
	}

	msgs := w.sent().Messages
	want := "Сегодня " + time.Now().In(loc).Format("2006-01-02") + ".\n" + promptRules + "\n\nContext:\n\n[1] Документ 1\n" + payment + "\n\nВопрос: «" + q + "»"
	if msgs[0].Content != want {
		t.Errorf("system message:\nwant %q\ngot  %q", want, msgs[0].Content)
	}
	if last := msgs[len(msgs)-1]; last.Role != "user" || last.Content != q {
		t.Errorf("the question is sent as typed, got %+v", last)
	}
}

func TestSystemPrompt_CategoryIsTheChosenCategorysName(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.withPrompt("Тема: «{{ .Category }}».", map[string]any{"categories": []map[string]any{category("Договоры", "Договоры поставки и услуг", w.kbID)}}, w.kbID)
	w.app.OpenAI.ScriptJSON(`{"category":"Договоры","standalone_question":"` + question + `"}`)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	if a := w.ask(question); a.end == nil {
		t.Fatalf("want an answer, got %+v", a.err)
	}
	if got := w.sent().Messages[0].Content; !strings.HasPrefix(got, "Тема: «Договоры».\n\n"+promptRules+"\n\nContext:\n") {
		t.Errorf("want the Category's name, then the rules and context:\n%s", got)
	}

	w.withPrompt("Тема: «{{ .Category }}».", nil, w.kbID) // no Categories: no Classification
	w.app.OpenAI.ScriptChat("30 дней [1].")
	w.ask(question)
	if got := w.sent().Messages[0].Content; !strings.HasPrefix(got, "Тема: «».\n\n") {
		t.Errorf("without Classification the Category is empty:\n%s", got)
	}
}

func TestSystemPrompt_ThatDoesNotParseOrRenderIsRejectedNamingTheFieldAndLine(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	for _, tc := range []struct{ prompt, message string }{
		{"Ты — юрист.\n{{ .Question }", "line 2: "},
		{"Вопрос: {{ .Questoin }}", "line 1:"},                // a misspelt field fails on the sample data
		{"{{ range .Chunk }}{{ .Text }}{{ end }}", "line 1:"}, // and so does a misspelt .Chunks
		{"{{ range .Chunks }}{{ .Meta.link.url }}{{ end }}", "line 1:"},
		{"{{ range 32769 }}x{{ end }}", "it renders past 32 KiB"},
	} {
		body := map[string]any{
			"name": "Юрбот 2", "system_prompt": tc.prompt, "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700,
			"history_window": 6, "top_k": 3, "not_found_reply": "Нет ответа.", "knowledge_base_ids": []uuid.UUID{w.kbID},
		}
		for _, call := range []struct{ method, path string }{{"PUT", "/api/apps/" + w.appID.String()}, {"POST", "/api/apps"}} {
			status, b := w.status(w.c, call.method, call.path, body)
			e := testkit.Decode[httpapi.ValidationErrors](t, b).Errors
			if status != http.StatusUnprocessableEntity || len(e) != 1 || e[0].Field != "system_prompt" || e[0].Code != "invalid_template" || !strings.HasPrefix(e[0].Message, tc.message) {
				t.Errorf("%s %q: want 422 invalid_template on system_prompt starting %q, got %d %s", call.method, tc.prompt, tc.message, status, b)
			}
		}
	}
}

func TestSystemPrompt_StoredBeforeTemplatesAndNotAValidOneIsSentAsPlainText(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	conn, err := pgx.Connect(t.Context(), w.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	for _, old := range []string{
		"Отвечай в формате {{имя}}.", // does not parse
		"Answer for {{.company}}.",   // parses, but fails on the template data
	} {
		if _, err := conn.Exec(t.Context(), `UPDATE apps SET system_prompt = $2 WHERE id = $1`, w.appID, old); err != nil {
			t.Fatal(err)
		}
		w.app.OpenAI.ScriptChat("30 дней [1].")
		if a := w.ask(question); a.end == nil {
			t.Fatalf("%q: want an answer, got %+v", old, a.err)
		}
		want := old + "\n\n" + promptRules + "\n\nContext:\n\n[1] Документ 1\n" + payment + "\n"
		if got := w.sent().Messages[0].Content; got != want {
			t.Errorf("system message:\nwant %q\ngot  %q", want, got)
		}
		// Saving it again is rejected.
		status, b := w.status(w.c, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
			"name": "Юрбот", "system_prompt": old, "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700,
			"history_window": 6, "top_k": 3, "not_found_reply": "Нет ответа.", "knowledge_base_ids": []uuid.UUID{w.kbID},
		})
		if e := testkit.Decode[httpapi.ValidationErrors](t, b).Errors; status != http.StatusUnprocessableEntity || len(e) != 1 || e[0].Code != "invalid_template" {
			t.Errorf("%q: want 422 invalid_template, got %d %s", old, status, b)
		}
	}
}

func TestSystemPrompt_ReadingChunksWithoutTheirTextStillSendsTheContext(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	w.withPrompt("{{ if .Chunks }}Найдено: {{ len .Chunks }}.{{ end }}", nil, w.kbID)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	w.ask(question)
	want := "Найдено: 1.\n\n" + promptRules + "\n\nContext:\n\n[1] Документ 1\n" + payment + "\n"
	if got := w.sent().Messages[0].Content; got != want {
		t.Errorf("system message:\nwant %q\ngot  %q", want, got)
	}
}

func TestSystemPrompt_TextAndContextGoInOnceAndChunkTextIsNotCappedOrRendered(t *testing.T) {
	t.Parallel()
	const typed = "Срок оплаты по договору поставки {{ .Question }} составляет 30 банковских дней." // ~130 bytes
	w := newWorld(t, false, typed)
	// 500 copies of the text would be far past 32 KiB; only its first goes in.
	w.withPrompt("{{ range .Chunks }}{{ $t := .Text }}{{ range 500 }}<{{ $t }}>{{ end }}{{ end }}", nil, w.kbID)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	if a := w.ask(question); a.end == nil {
		t.Fatalf("want an answer, got %+v", a.err)
	}
	want := "<" + typed + ">" + strings.Repeat("<>", 499) + "\n\n" + promptRules
	if got := w.sent().Messages[0].Content; got != want {
		t.Errorf("system message:\nwant %q\ngot  %q", want, got)
	}

	w.withPrompt("{{ range 3 }}{{ $.Context }}|{{ end }}", nil, w.kbID)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	w.ask(question)
	want = promptRules + "\n\nContext:\n\n[1] Документ 1\n" + typed + "\n|||"
	if got := w.sent().Messages[0].Content; got != want {
		t.Errorf("system message:\nwant %q\ngot  %q", want, got)
	}

	// With a Chunk's .Text laid out, .Context brings only the rules: the text goes in once.
	w.withPrompt("{{ .Context }}\n{{ range .Chunks }}[{{ .N }}] {{ .Text }}{{ end }}", nil, w.kbID)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	w.ask(question)
	want = promptRules + "\n[1] " + typed
	if got := w.sent().Messages[0].Content; got != want {
		t.Errorf("system message:\nwant %q\ngot  %q", want, got)
	}
}

func TestSystemPrompt_RenderingPastTheCapOnRealDataFailsTheAnswerWithoutAChatCallOrDetails(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services)
	// One sample Chunk at save renders 20000 bytes; the two Chunks retrieved render 40000.
	w.withPrompt("{{ range .Chunks }}{{ range 20000 }}x{{ end }}{{ end }}", nil, w.kbID)
	chats := len(w.app.OpenAI.ChatRequests())
	a := w.ask(question)
	if a.err == nil || a.err.Code != "prompt_error" || a.err.Message != "the App's system prompt could not be rendered" {
		t.Errorf("want a prompt_error with the fixed message, got %+v %+v", a.end, a.err)
	}
	if len(w.app.OpenAI.ChatRequests()) != chats {
		t.Error("no chat call is made")
	}
	if m := w.conversation(a.start.ConversationId).Messages; len(m) != 2 || !m[1].Interrupted || m[1].Content != "" {
		t.Errorf("the answer is saved empty and interrupted, as on a provider error: %+v", m)
	}

	// Exactly at the cap is fine.
	w.withPrompt("{{ range 32768 }}x{{ end }}", nil, w.kbID)
	w.app.OpenAI.ScriptChat("30 дней [1].")
	if a := w.ask(question); a.end == nil || !strings.HasPrefix(w.sent().Messages[0].Content, strings.Repeat("x", 32768)+"\n\n"+promptRules) {
		t.Errorf("a prompt of exactly 32 KiB renders, got %+v", a.err)
	}
}
