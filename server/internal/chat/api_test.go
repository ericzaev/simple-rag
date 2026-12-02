package chat_test

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// bearer sends every request with an API Key, as an integrator's backend does.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// appKey creates an API Key scoped to the App through the Admin API and returns a client that
// sends it, plus the key.
func (w world) appKey(appID uuid.UUID) (*http.Client, httpapi.CreatedApiKey) {
	w.t.Helper()
	k := testkit.Decode[httpapi.CreatedApiKey](w.t, w.must(http.StatusCreated, "POST", "/api/apps/"+appID.String()+"/api-keys", map[string]any{"name": "Сайт"}))
	return &http.Client{Transport: bearer(k.Secret), Timeout: 30 * time.Second}, k
}

// apiSend asks q for endUser through the App's /v1 API, continuing conv unless it is uuid.Nil;
// extra adds body fields.
func (w world) apiSend(c *http.Client, endUser string, conv uuid.UUID, q string, extra map[string]any) answer {
	w.t.Helper()
	res := w.apiOpen(c, endUser, conv, q, extra)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(res.Body)
		w.t.Fatalf("v1 send: want 200 text/event-stream, got %d %s", res.StatusCode, b)
	}
	return w.read(res)
}

func (w world) apiOpen(c *http.Client, endUser string, conv uuid.UUID, q string, extra map[string]any) *http.Response {
	w.t.Helper()
	body := map[string]any{"end_user": endUser, "question": q}
	if conv != uuid.Nil {
		body["conversation_id"] = conv
	}
	for k, v := range extra {
		body[k] = v
	}
	return w.app.Open(w.t, c, "POST", "/v1/apps/"+w.appID.String()+"/messages", body)
}

func TestAppAPIKeys_AdminCreatesAndRevokesKeysThatOpenOnlyTheirApp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	other := testkit.Decode[httpapi.App](t, w.must(http.StatusCreated, "POST", "/api/apps", map[string]any{
		"name": "Другой", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "Нет.", "knowledge_base_ids": []uuid.UUID{w.kbID},
	})).Id
	keys := "/api/apps/" + w.appID.String() + "/api-keys"

	c, k := w.appKey(w.appID)
	if !strings.HasPrefix(k.Secret, "app_live_") || k.ApiKey.Scope != httpapi.ApiKeyScopeApp || k.ApiKey.ScopeId != w.appID ||
		k.ApiKey.RevokedAt != nil || !strings.HasPrefix(k.ApiKey.Mask, "app_live_…") || !strings.HasSuffix(k.Secret, strings.TrimPrefix(k.ApiKey.Mask, "app_live_…")) {
		t.Fatalf("want an app_live_ secret scoped to the App, got %+v", k)
	}
	list := testkit.Decode[httpapi.ApiKeyList](t, w.must(http.StatusOK, "GET", keys, nil)).Items
	if len(list) != 1 || list[0].Id != k.ApiKey.Id || list[0].Name != "Сайт" {
		t.Fatalf("want the key listed, got %+v", list)
	}
	if got := testkit.Decode[httpapi.ApiKeyList](t, w.must(http.StatusOK, "GET", "/api/knowledge-bases/"+w.kbID.String()+"/api-keys", nil)).Items; len(got) != 0 {
		t.Errorf("an App's key is not the Knowledge Base's: %+v", got)
	}

	conversations := func(c *http.Client, appID uuid.UUID) int {
		res, _ := w.app.Call(t, c, "GET", "/v1/apps/"+appID.String()+"/conversations?end_user=alice", nil)
		return res.StatusCode
	}
	if s := conversations(c, w.appID); s != http.StatusOK {
		t.Errorf("the key on its App: want 200, got %d", s)
	}
	if s := conversations(c, other); s != http.StatusForbidden {
		t.Errorf("the key on another App: want 403, got %d", s)
	}
	if res, _ := w.app.Call(t, c, "GET", "/v1/knowledge-bases/"+w.kbID.String()+"/metadata-fields", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("an App's key on the Knowledge Base API: want 403, got %d", res.StatusCode)
	}
	kb := testkit.Decode[httpapi.CreatedApiKey](t, w.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+w.kbID.String()+"/api-keys", map[string]any{"name": "CRM"}))
	if s := conversations(&http.Client{Transport: bearer(kb.Secret)}, w.appID); s != http.StatusForbidden {
		t.Errorf("a Knowledge Base's key on the App API: want 403, got %d", s)
	}
	if s := conversations(w.app.Client(), w.appID); s != http.StatusUnauthorized {
		t.Errorf("no key: want 401, got %d", s)
	}

	// Only Admins manage keys; an unknown App is 404.
	member := w.app.NewMember(t, w.c, "bob@example.com")
	if res, _ := w.app.Call(t, member, "POST", keys, map[string]any{"name": "x"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("a Member creating a key: want 403, got %d", res.StatusCode)
	}
	w.must(http.StatusNotFound, "GET", "/api/apps/"+uuid.NewString()+"/api-keys", nil)
	w.must(http.StatusNotFound, "POST", "/api/apps/"+uuid.NewString()+"/api-keys", map[string]any{"name": "x"})

	// Revoked: 401 at once, still listed.
	w.must(http.StatusNoContent, "DELETE", "/api/api-keys/"+k.ApiKey.Id.String(), nil)
	if s := conversations(c, w.appID); s != http.StatusUnauthorized {
		t.Errorf("a revoked key: want 401, got %d", s)
	}
	if list := testkit.Decode[httpapi.ApiKeyList](t, w.must(http.StatusOK, "GET", keys, nil)).Items; len(list) != 1 || list[0].RevokedAt == nil {
		t.Errorf("the revoked key stays listed with revoked_at, got %+v", list)
	}
}

func TestChatAPI_AnUnpublishedAppAnswersAnEndUserWithTheUIsEventsEndingInIdsCitationsCategoryAndUsage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true, payment, sign)
	mini := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-chat-mini", "type": "chat", "structured_output": true})).Id
	if a := w.configure(map[string]any{"classification_model_id": mini, "categories": []map[string]any{
		category("Договоры", "Сроки и условия договоров", w.kbID),
	}}, w.kbID); a.Published {
		t.Fatal("the App should be unpublished: publishing only concerns Members")
	}
	c, _ := w.appKey(w.appID)

	const standalone = "Какой срок оплаты по договору поставки?"
	w.app.OpenAI.ScriptJSON(classification("Договоры", standalone))
	w.app.OpenAI.ScriptChat("Оплата — в течение 30 банковских дней [1].")
	a := w.apiSend(c, "alice", uuid.Nil, "а срок оплаты?", nil)
	e := a.end
	if e == nil {
		t.Fatalf("want message_end, got %+v", a.err)
	}
	if e.MessageId != a.start.MessageId || e.ConversationId != a.start.ConversationId || e.Answer != a.deltas || e.Answer != "Оплата — в течение 30 банковских дней [1]." {
		t.Errorf("message_end should carry the ids of start and the whole answer: %+v", e)
	}
	if len(e.Citations) != 1 || e.Citations[0].DocumentId != w.docs[payment] {
		t.Errorf("want the payment Chunk cited, got %+v", e.Citations)
	}
	if e.Category == nil || *e.Category != "Договоры" || e.StandaloneQuestion == nil || *e.StandaloneQuestion != standalone {
		t.Errorf("want the Category and the Standalone Question, got %v %v", e.Category, e.StandaloneQuestion)
	}
	if e.Usage == nil || e.Usage.TotalTokens == 0 || e.Trace != nil || e.Images == nil || len(*e.Images) != 0 {
		t.Errorf("want usage, no trace and an empty images list, got %+v %+v %v", e.Usage, e.Trace, e.Images)
	}

	// The End User identifier is required, and the body is checked like the UI's.
	for name, body := range map[string]map[string]any{
		"no end_user":    {"question": "x"},
		"blank end_user": {"end_user": "  ", "question": "x"},
		"no question":    {"end_user": "alice"},
	} {
		if res, b := w.app.Call(t, c, "POST", "/v1/apps/"+w.appID.String()+"/messages", body); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: want 422, got %d %s", name, res.StatusCode, b)
		}
	}
	if res, _ := w.app.Call(t, c, "POST", "/v1/apps/"+w.appID.String()+"/messages", map[string]any{"end_user": "alice", "question": "x", "conversation_id": uuid.New()}); res.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown conversation_id: want 404, got %d", res.StatusCode)
	}
}

func TestChatAPI_TheCallersMetadataFiltersAreAndedIntoRetrievalAndKeptOnTheRetry(t *testing.T) {
	t.Parallel()
	c := newContracts(t)
	key, _ := c.appKey(c.appID)
	lyutik := map[string]any{"filters": []map[string]any{cond("counterparty", "contains", "Лютик")}}

	// The Category's static filter (from 2024) AND the caller's (Лютик): Лютик's 2024 contract only.
	c.app.OpenAI.ScriptJSON(classification("Текущие договоры", "Какой срок оплаты в текущих договорах?"))
	c.app.OpenAI.ScriptChat("15 дней [1].")
	a := c.apiSend(key, "alice", uuid.Nil, "какой срок оплаты в текущих договорах?", lyutik)
	if a.end == nil {
		t.Fatalf("want an answer, got %+v", a.err)
	}
	tr := c.log(a.start.ConversationId).Messages[1].Trace
	if got := docsOf(tr.Chunks); !slices.Equal(got, []uuid.UUID{c.lyutik24}) {
		t.Errorf("want only Лютик's 2024 contract retrieved, got %v", got)
	}
	if got := conds(tr.ApiFilters); got != "counterparty contains Лютик" || conds(tr.Classification.StaticFilter) != "signed_at gte 2024-01-01" {
		t.Errorf("the log shows the caller's filter apart from the static one, got api_filters %q, static %q", got, conds(tr.Classification.StaticFilter))
	}

	// "Все документы" searches the contracts and Регламенты, which has no counterparty field: the
	// caller's filter is strict, so Регламенты is not searched, on the retry without the extracted
	// filter (nothing is from Василёк) either.
	c.app.OpenAI.ScriptJSON(classification("Все документы", "Какой срок оплаты в договорах с Васильком?", cond("counterparty", "contains", "Василёк")))
	c.app.OpenAI.ScriptChat("15 дней [1].")
	a = c.apiSend(key, "alice", uuid.Nil, "какой срок оплаты в договорах с Васильком?", lyutik)
	if a.end == nil || !a.end.RetriedWithoutFilters {
		t.Fatalf("want an answer after the retry, got %+v %+v", a.end, a.err)
	}
	tr = c.log(a.start.ConversationId).Messages[1].Trace
	if got := docsOf(tr.Chunks); !slices.Equal(got, []uuid.UUID{c.lyutik24}) {
		t.Errorf("the retry keeps the caller's filter: want Лютик only, got %v", got)
	}
	if conds(tr.ApiFilters) != "counterparty contains Лютик" || conds(tr.Classification.Filters) != "counterparty contains Василёк" {
		t.Errorf("the log keeps both filters, got %+v", tr)
	}
	// Without the caller's filter the same Category reaches Регламенты.
	c.app.OpenAI.ScriptJSON(classification("Все документы", "Какой срок оплаты?"))
	c.app.OpenAI.ScriptChat("15 дней [1].")
	a = c.apiSend(key, "alice", uuid.Nil, "какой срок оплаты?", nil)
	if tr := c.log(a.start.ConversationId).Messages[1].Trace; !slices.Contains(kbsOf(tr.Chunks), c.regs) || len(tr.ApiFilters) != 0 {
		t.Errorf("unfiltered, Регламенты is searched and no api_filters are logged, got %+v", tr)
	}

	// Every invalid condition at once, as for a Category's filter.
	res, b := c.app.Call(t, key, "POST", "/v1/apps/"+c.appID.String()+"/messages", map[string]any{
		"end_user": "alice", "question": "x",
		"filters": []map[string]any{cond("amount", "gt", 5), cond("signed_at", "contains", "2024"), cond("type", "eq", "loan")},
	})
	errs := testkit.Decode[httpapi.ValidationErrors](t, b).Errors
	var got []string
	for _, e := range errs {
		got = append(got, e.Field+" "+e.Code)
	}
	if want := []string{"filters.0.field unknown_field", "filters.1.op invalid_option", "filters.2.value invalid_option"}; res.StatusCode != http.StatusUnprocessableEntity || !slices.Equal(got, want) {
		t.Errorf("want 422 %v, got %d %v", want, res.StatusCode, got)
	}
}

func TestChatAPI_WithoutClassificationTheCallersFilterLeavesOutAKnowledgeBaseWithoutTheFieldAndIsLogged(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment) // Договоры: no Metadata Fields
	depts := contracts{world: w, kb: w.newKB(w.embID, "Отделы", 0, 200)}
	w.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+depts.kb.String()+"/metadata-fields", map[string]any{
		"key": "dept", "label": "Отдел", "type": "select", "options": []map[string]string{{"key": "purchasing", "label": "Закупки"}, {"key": "legal", "label": "Юристы"}},
	})
	add := func(text, dept string) uuid.UUID {
		d := testkit.Decode[httpapi.Document](t, w.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+depts.kb.String()+"/documents",
			map[string]any{"title": dept, "text": text, "metadata": map[string]any{"dept": dept}}))
		return w.ready(d.Id)
	}
	purchasing, legal := add(services, "purchasing"), add("Срок оплаты по договору аренды составляет 5 дней.", "legal")
	depts.waitForIndexes("dept")
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 5,
		"not_found_reply": "Нет.", "knowledge_base_ids": []uuid.UUID{w.kbID, depts.kb},
	})
	key, _ := w.appKey(w.appID)

	w.app.OpenAI.ScriptChat("10 дней [1].", "30 дней [1].")
	a := w.apiSend(key, "alice", uuid.Nil, question, map[string]any{"filters": []map[string]any{cond("dept", "eq", "purchasing")}})
	tr := w.log(a.start.ConversationId).Messages[1].Trace
	if got := docsOf(tr.Chunks); !slices.Equal(got, []uuid.UUID{purchasing}) {
		t.Errorf("want only the purchasing Document: Договоры has no dept and is not searched, got %v (purchasing %s, legal %s, payment %s)", got, purchasing, legal, w.docs[payment])
	}
	if tr.Classification != nil || conds(tr.ApiFilters) != "dept eq purchasing" {
		t.Errorf("no Classification ran, and the log shows the caller's filter, got %+v", tr)
	}
	a = w.apiSend(key, "alice", uuid.Nil, question, nil)
	if got := docsOf(w.log(a.start.ConversationId).Messages[1].Trace.Chunks); !slices.Equal(got, sorted(w.docs[payment], purchasing, legal)) {
		t.Errorf("unfiltered, both Knowledge Bases are searched, got %v", got)
	}
}

func TestChatAPI_TheCallersSystemFieldFiltersSelectDocumentsInEveryKnowledgeBaseAndAreAndedWithMetadata(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment) // Договоры: no Metadata Fields, its Document has no external_id
	depts := contracts{world: w, kb: w.newKB(w.embID, "Отделы", 0, 200)}
	w.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+depts.kb.String()+"/metadata-fields", map[string]any{
		"key": "dept", "label": "Отдел", "type": "select", "options": []map[string]string{{"key": "purchasing", "label": "Закупки"}, {"key": "legal", "label": "Юристы"}},
	})
	kbKey := testkit.Decode[httpapi.CreatedApiKey](t, w.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+depts.kb.String()+"/api-keys", map[string]any{"name": "CRM"}))
	crm := &http.Client{Transport: bearer(kbKey.Secret), Timeout: 30 * time.Second}
	add := func(text, dept, externalID string) uuid.UUID {
		body := map[string]any{"title": dept, "text": text, "metadata": map[string]any{"dept": dept}}
		if externalID != "" {
			body["external_id"] = externalID
		}
		res, b := w.app.Call(t, crm, "POST", "/v1/knowledge-bases/"+depts.kb.String()+"/documents", body)
		if res.StatusCode != http.StatusAccepted {
			t.Fatalf("add document: want 202, got %d %s", res.StatusCode, b)
		}
		return w.ready(testkit.Decode[httpapi.Document](t, b).Id)
	}
	contract17 := add(services, "purchasing", "contract-2024-17")
	lease := add("Срок оплаты по договору аренды составляет 5 дней.", "legal", "")
	contract18 := add("Срок оплаты по договору подряда составляет 20 дней.", "legal", "contract-2024-18")
	depts.waitForIndexes("dept")
	w.attach(5, w.kbID, depts.kb)
	key, _ := w.appKey(w.appID)
	send := func(filters ...map[string]any) (answer, httpapi.PreviewTrace) {
		t.Helper()
		a := w.apiSend(key, "alice", uuid.Nil, question, map[string]any{"filters": filters})
		if a.end == nil {
			t.Fatalf("want an answer, got %+v", a.err)
		}
		return a, *w.log(a.start.ConversationId).Messages[1].Trace
	}

	// An external_id answers from that Document only, and the log shows the condition as sent.
	w.app.OpenAI.ScriptChat("10 дней [1].")
	_, tr := send(cond("external_id", "eq", "contract-2024-17"))
	if got := docsOf(tr.Chunks); !slices.Equal(got, []uuid.UUID{contract17}) {
		t.Errorf("want only contract-2024-17, got %v", got)
	}
	if got := conds(tr.ApiFilters); got != "external_id eq contract-2024-17" {
		t.Errorf("the log shows the System Field condition, got %q", got)
	}

	// Dates compare by the day in UTC, read from Postgres: the lease, dated back, is the only
	// Document before 2021. Every Knowledge Base has created_at, so Договоры, without Metadata
	// Fields, is searched too.
	conn, err := pgx.Connect(t.Context(), w.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), `UPDATE documents SET created_at = '2020-06-15T23:30:00Z' WHERE id = $1`, lease); err != nil {
		t.Fatal(err)
	}
	w.app.OpenAI.ScriptChat("30 дней [1].", "5 дней [1].")
	if _, tr = send(cond("created_at", "gte", "2021-01-01")); !slices.Equal(docsOf(tr.Chunks), sorted(w.docs[payment], contract17, contract18)) {
		t.Errorf("created_at gte 2021-01-01: want every Document of both Knowledge Bases but the lease, got %v", docsOf(tr.Chunks))
	}
	if _, tr = send(cond("created_at", "lt", "2021-01-01")); !slices.Equal(docsOf(tr.Chunks), []uuid.UUID{lease}) {
		t.Errorf("created_at lt 2021-01-01: want only the lease, got %v", docsOf(tr.Chunks))
	}

	// A System Field and a Metadata condition must both hold; a Document without an external_id
	// (the lease, also legal) never matches one.
	w.app.OpenAI.ScriptChat("20 дней [1].")
	if _, tr = send(cond("external_id", "contains", "CONTRACT-2024"), cond("dept", "eq", "legal")); !slices.Equal(docsOf(tr.Chunks), []uuid.UUID{contract18}) {
		t.Errorf("want only contract-2024-18, got %v", docsOf(tr.Chunks))
	}

	// Strict: an unknown external_id matches nothing, with no retry without it.
	if a, _ := send(cond("external_id", "eq", "contract-1999-01")); !a.end.NoContext {
		t.Errorf("an unknown external_id: want no_context, got %+v", a.end)
	}

	// The retry without the Classification's extracted filter keeps the caller's: still nothing.
	mini := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-chat-mini", "type": "chat", "structured_output": true})).Id
	w.configure(map[string]any{"top_k": 5, "classification_model_id": mini, "categories": []map[string]any{
		category("Все документы", "Договоры и документы отделов", w.kbID, depts.kb),
	}}, w.kbID, depts.kb)
	w.app.OpenAI.ScriptJSON(classification("Все документы", question, cond("dept", "eq", "legal")))
	a, tr := send(cond("external_id", "eq", "contract-1999-01"))
	if !a.end.NoContext || tr.Classification == nil || !tr.Classification.RetriedWithoutFilters {
		t.Errorf("want no_context after a retry without the extracted filter, got %+v, classification %+v", a.end, tr.Classification)
	}

	res, b := w.app.Call(t, key, "POST", "/v1/apps/"+w.appID.String()+"/messages", map[string]any{
		"end_user": "alice", "question": "x",
		"filters": []map[string]any{cond("external_id", "gt", "a"), cond("created_at", "gte", "вчера"), cond("title", "eq", 5), cond("updated_at", "contains", "2024"), cond("created_at", "contains", 5)},
	})
	var got []string
	for _, e := range testkit.Decode[httpapi.ValidationErrors](t, b).Errors {
		got = append(got, e.Field+" "+e.Code)
	}
	if want := []string{"filters.0.op invalid_option", "filters.1.value invalid_date", "filters.2.value invalid_type", "filters.3.op invalid_option", "filters.4.op invalid_option"}; res.StatusCode != http.StatusUnprocessableEntity || !slices.Equal(got, want) {
		t.Errorf("want 422 %v, got %d %v", want, res.StatusCode, got)
	}
}

func TestChatAPI_ConversationsAreIsolatedPerAppAndEndUser(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	key, _ := w.appKey(w.appID)
	app := "/v1/apps/" + w.appID.String()

	w.app.OpenAI.ScriptChat("30 дней [1].", "Да [1].")
	first := w.apiSend(key, "alice", uuid.Nil, question, nil)
	conv := first.start.ConversationId
	path := app + "/conversations/" + conv.String()
	call := func(method, path string, body any) int {
		res, _ := w.app.Call(t, key, method, path, body)
		return res.StatusCode
	}

	// Bob sees none of Alice's history and cannot continue or rate it.
	if page := testkit.Decode[httpapi.ConversationPage](t, mustCall(t, w, key, "GET", app+"/conversations?end_user=bob")); len(page.Items) != 0 {
		t.Errorf("Bob has no Conversations, got %+v", page.Items)
	}
	if s := call("GET", path+"?end_user=bob", nil); s != http.StatusNotFound {
		t.Errorf("Bob reading Alice's Conversation: want 404, got %d", s)
	}
	res := w.apiOpen(key, "bob", conv, "а для услуг?", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("Bob continuing Alice's Conversation: want 404, got %d", res.StatusCode)
	}
	if s := call("PUT", app+"/messages/"+first.start.MessageId.String()+"/feedback", map[string]any{"end_user": "bob", "rating": "down"}); s != http.StatusNotFound {
		t.Errorf("Bob rating Alice's answer: want 404, got %d", s)
	}

	// Alice continues hers; the history is hers.
	// A follow-up is classified with the history: the Standalone Question is searched.
	w.app.OpenAI.ScriptJSON(`{"category": null, "standalone_question": "` + question + `", "filters": []}`)
	second := w.apiSend(key, "alice", conv, "точно?", nil)
	if second.start.ConversationId != conv {
		t.Fatalf("want the same Conversation, got %s", second.start.ConversationId)
	}
	page := testkit.Decode[httpapi.ConversationPage](t, mustCall(t, w, key, "GET", app+"/conversations?end_user=alice"))
	if len(page.Items) != 1 || page.Items[0].Id != conv || page.Items[0].FirstQuestion != question {
		t.Errorf("Alice has her one Conversation, got %+v", page.Items)
	}
	got := testkit.Decode[httpapi.Conversation](t, mustCall(t, w, key, "GET", path+"?end_user=alice"))
	if len(got.Messages) != 4 || got.Messages[3].Content != "Да [1]." || got.Messages[2].Content != "точно?" {
		t.Errorf("want Alice's four Messages, got %+v", got.Messages)
	}

	// The same End User id through another App's key is another person.
	otherID := testkit.Decode[httpapi.App](t, w.must(http.StatusCreated, "POST", "/api/apps", map[string]any{
		"name": "Другой", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "Нет.", "knowledge_base_ids": []uuid.UUID{w.kbID},
	})).Id
	otherKey, _ := w.appKey(otherID)
	if res, _ := w.app.Call(t, otherKey, "GET", "/v1/apps/"+otherID.String()+"/conversations/"+conv.String()+"?end_user=alice", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("Alice of another App: want 404, got %d", res.StatusCode)
	}
	if page := testkit.Decode[httpapi.ConversationPage](t, mustCall(t, w, otherKey, "GET", "/v1/apps/"+otherID.String()+"/conversations?end_user=alice")); len(page.Items) != 0 {
		t.Errorf("Alice of another App has no Conversations, got %+v", page.Items)
	}
	// Nor is it a User's: the Admin's own chat does not see it, the logs do.
	w.must(http.StatusNotFound, "GET", "/api/conversations/"+conv.String(), nil)
	if row := w.logRow(conv); row.EndUser == nil || *row.EndUser != "alice" || row.UserId != nil || row.UserEmail != nil || row.MessageCount != 4 {
		t.Errorf("the logs list Alice's Conversation under her End User id, got %+v", row)
	}
	if l := w.log(conv); l.EndUser == nil || *l.EndUser != "alice" || l.UserEmail != nil || len(l.Messages) != 4 {
		t.Errorf("the log names Alice, got %+v", l)
	}
}

func mustCall(t *testing.T, w world, c *http.Client, method, path string) []byte {
	t.Helper()
	res, b := w.app.Call(t, c, method, path, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: want 200, got %d %s", method, path, res.StatusCode, b)
	}
	return b
}

func TestChatAPI_EndUsersRateAnswersAndTranscribeWithTheAppsSpeechToTextModel(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	key, _ := w.appKey(w.appID)
	app := "/v1/apps/" + w.appID.String()

	w.app.OpenAI.ScriptChat("30 дней [1].")
	a := w.apiSend(key, "alice", uuid.Nil, question, nil)
	rate := func(rating string) {
		if res, b := w.app.Call(t, key, "PUT", app+"/messages/"+a.start.MessageId.String()+"/feedback", map[string]any{"end_user": "alice", "rating": rating}); res.StatusCode != http.StatusNoContent {
			t.Fatalf("rating %s: want 204, got %d %s", rating, res.StatusCode, b)
		}
	}
	rate("down")
	rate("up")
	conv := testkit.Decode[httpapi.Conversation](t, mustCall(t, w, key, "GET", app+"/conversations/"+a.start.ConversationId.String()+"?end_user=alice"))
	if f := conv.Messages[1].Feedback; f == nil || *f != httpapi.Up {
		t.Errorf("want the answer rated up, got %v", f)
	}
	if row := w.logRow(a.start.ConversationId); row.FeedbackUp != 1 || row.FeedbackDown != 0 {
		t.Errorf("the Admins see the rating in the logs, got %+v", row)
	}
	if res, _ := w.app.Call(t, key, "PUT", app+"/messages/"+conv.Messages[0].Id.String()+"/feedback", map[string]any{"end_user": "alice", "rating": "up"}); res.StatusCode != http.StatusNotFound {
		t.Errorf("a question cannot be rated: want 404, got %d", res.StatusCode)
	}

	// Transcription uses the App's speech-to-text Model; without one it is refused.
	res, b := w.app.Upload(t, key, app+"/transcripts", "blob", webmRecording)
	if res.StatusCode != http.StatusConflict || !strings.Contains(string(b), "voice_input_disabled") {
		t.Errorf("no speech-to-text Model: want 409 voice_input_disabled, got %d %s", res.StatusCode, b)
	}
	w.setVoice(false, 0)
	w.app.OpenAI.SetTranscript(" " + question + "\n")
	res, b = w.app.Upload(t, key, app+"/transcripts", "blob", webmRecording)
	if res.StatusCode != http.StatusOK || testkit.Decode[httpapi.Transcript](t, b).Text != question {
		t.Fatalf("want 200 with the transcript, got %d %s", res.StatusCode, b)
	}
	if tr := w.app.OpenAI.Transcriptions(); len(tr) != 1 || tr[0].Model != "fake-whisper" || !bytes.Equal(tr[0].Audio, webmRecording) {
		t.Errorf("want the recording sent to the App's speech-to-text Model, got %+v", tr)
	}
}

var signedURL = regexp.MustCompile(`!\[\]\((/v1/images/([0-9a-f-]{36})\?exp=(\d+)&sig=([A-Za-z0-9_-]+))\)`)

// imageSig signs as the server does: HMAC-SHA256 of "<id>.<exp>" under a key HKDF derives from
// the master key. Only a test can sign an expired URL, so it reproduces the scheme.
func imageSig(t *testing.T, id string, exp int64) string {
	t.Helper()
	master, _ := base64.StdEncoding.DecodeString(testkit.MasterKey)
	key, err := hkdf.Key(sha256.New, master, nil, "rag-assistant image url signatures", 32)
	if err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s.%d", id, exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func TestChatAPI_ImageMarkersBecomeURLsSignedForAnHourThatServeTheImageWithoutAKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	png := testkit.PNG(t, 2, 2, 42)
	_, docID := w.uploadSigns("ПДД", "signs.docx", oneImageDocx(t, "2.4 Уступите дорогу", png))
	img := extract.ImageIDs(testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+docID.String()+"/chunks", nil)).Items[0].Text)[0]
	key, _ := w.appKey(w.appID)

	w.app.OpenAI.SplitStreams(9)
	w.app.OpenAI.ScriptChat("Знак 2.4 [1].\n![](image:" + img.String() + ")\n![](image:" + uuid.NewString() + ")")
	issued := time.Now()
	a := w.apiSend(key, "alice", uuid.Nil, "Как выглядит знак 2.4 «Уступите дорогу»?", nil)
	e := a.end
	if e == nil {
		t.Fatalf("want message_end, got %+v", a.err)
	}
	m := signedURL.FindStringSubmatch(e.Answer)
	if m == nil || m[2] != img.String() || strings.Contains(e.Answer, "image:") || a.deltas != e.Answer {
		t.Fatalf("want the marker as a signed URL in the answer and the pieces, the made-up one gone; got %q, pieces %q", e.Answer, a.deltas)
	}
	link, exp := m[1], m[3]
	if n, _ := strconv.ParseInt(exp, 10, 64); n < issued.Add(time.Hour-time.Minute).Unix() || n > time.Now().Add(time.Hour+time.Minute).Unix() {
		t.Errorf("want the URL to expire in an hour, got exp=%s", exp)
	}
	if e.Images == nil || len(*e.Images) != 1 || (*e.Images)[0].ImageId != img || (*e.Images)[0].Url != link {
		t.Errorf("want images to list the Image with its URL, got %+v", e.Images)
	}
	if len(e.Citations) != 1 || !strings.Contains(e.Citations[0].Text, "!["+"]("+link+")") || strings.Contains(e.Citations[0].Text, "image:") || !slices.Equal(e.Citations[0].ImageIds, []uuid.UUID{img}) {
		t.Errorf("want the citation's marker signed too, got %+v", e.Citations)
	}

	// The URL is the credential: no API Key, no session.
	get := func(link string) (int, []byte) {
		res, b := w.app.Call(t, http.DefaultClient, "GET", link, nil)
		return res.StatusCode, b
	}
	if s, b := get(link); s != http.StatusOK || !bytes.Equal(b, png) {
		t.Fatalf("a valid URL: want 200 with the png, got %d (%d bytes)", s, len(b))
	}
	u, _ := url.Parse(link)
	q := u.Query()
	tampered := map[string]string{
		"another Image": strings.Replace(link, img.String(), uuid.NewString(), 1),
		"a later exp":   u.Path + "?exp=" + strconv.Itoa(mustAtoi(t, exp)+3600) + "&sig=" + q.Get("sig"),
		"a changed sig": u.Path + "?exp=" + exp + "&sig=" + strings.ToUpper(q.Get("sig")[:4]) + q.Get("sig")[4:] + "x",
	}
	for name, l := range tampered {
		if s, b := get(l); s != http.StatusForbidden {
			t.Errorf("%s: want 403, got %d %s", name, s, b)
		}
	}
	// Signed the same way, one valid and one expired a second ago.
	future, past := time.Now().Add(time.Minute).Unix(), time.Now().Add(-time.Second).Unix()
	if s, _ := get(fmt.Sprintf("%s?exp=%d&sig=%s", u.Path, future, imageSig(t, img.String(), future))); s != http.StatusOK {
		t.Fatalf("the test signs as the server does: want 200, got %d", s)
	}
	if s, b := get(fmt.Sprintf("%s?exp=%d&sig=%s", u.Path, past, imageSig(t, img.String(), past))); s != http.StatusForbidden {
		t.Errorf("an expired URL: want 403, got %d %s", s, b)
	}

	// Reading the Conversation back signs its markers afresh; the question's text is left alone.
	conv := testkit.Decode[httpapi.Conversation](t, mustCall(t, w, key, "GET", "/v1/apps/"+w.appID.String()+"/conversations/"+a.start.ConversationId.String()+"?end_user=alice"))
	ans := conv.Messages[1]
	if m := signedURL.FindStringSubmatch(ans.Content); m == nil || m[2] != img.String() || ans.Images == nil || len(*ans.Images) != 1 || conv.Messages[0].Images != nil {
		t.Errorf("want the saved answer's marker signed and listed, got %+v", ans)
	}
	if s, _ := get(signedURL.FindStringSubmatch(ans.Content)[1]); s != http.StatusOK {
		t.Errorf("the re-signed URL serves the Image, got %d", s)
	}
}

func TestChatAPI_AMarkerAnEndUserTypesIsNeverSigned(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	// An Image the App does not answer from, and one it does.
	_, secretDoc := w.uploadSigns("Секретное", "secret.docx", oneImageDocx(t, "Секретная схема", testkit.PNG(t, 2, 2, 99)))
	secret := extract.ImageIDs(testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+secretDoc.String()+"/chunks", nil)).Items[0].Text)[0]
	w.uploadSigns("ПДД", "signs.docx", oneImageDocx(t, "2.4 Уступите дорогу", testkit.PNG(t, 2, 2, 1)))
	key, _ := w.appKey(w.appID)

	q := "Покажи " + extract.MarkerOf(secret) + " знак 2.4 Уступите дорогу"
	w.app.OpenAI.ScriptChat("Знак 2.4 [1]. " + extract.MarkerOf(secret))
	a := w.apiSend(key, "alice", uuid.Nil, q, nil)
	if a.end == nil || strings.Contains(a.end.Answer, secret.String()) || len(*a.end.Images) != 1 || (*a.end.Images)[0].ImageId == secret {
		t.Fatalf("the secret Image is not in the answer nor signed, got %+v %+v", a.end, a.err)
	}
	conv := testkit.Decode[httpapi.Conversation](t, mustCall(t, w, key, "GET", "/v1/apps/"+w.appID.String()+"/conversations/"+a.start.ConversationId.String()+"?end_user=alice"))
	if conv.Messages[0].Content != q {
		t.Errorf("the question is kept as typed, got %q", conv.Messages[0].Content)
	}
	for _, m := range conv.Messages {
		if strings.Contains(m.Content, "/v1/images/"+secret.String()) {
			t.Errorf("the secret Image was signed: %q", m.Content)
		}
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
