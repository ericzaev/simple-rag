package chat_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// contracts is the spec's worked example: a Knowledge Base "Договоры" with counterparty (text),
// signed_at (date) and type (select), holding four contracts, and an App whose Categories split it
// into current (signed from 2024) and archive (before 2024), plus Регламенты on its own.
type contracts struct {
	world
	kb, regs                                     uuid.UUID
	romashka24, romashka23, romashka22, lyutik24 uuid.UUID
}

const (
	textRomashka24 = "Договор поставки, срок оплаты 30 дней."
	textRomashka23 = "Договор поставки, срок оплаты 45 дней."
	textRomashka22 = "Договор поставки, срок оплаты 60 дней."
	textLyutik24   = "Договор поставки, срок оплаты 15 дней."
)

func newContracts(t *testing.T) contracts {
	t.Helper()
	w := newWorld(t, false)
	c := contracts{world: w, kb: w.addKB("Договоры с контрагентами", 0), regs: w.addKB("Регламенты", 0, rules)}
	fields := "/api/knowledge-bases/" + c.kb.String() + "/metadata-fields"
	for _, f := range []map[string]any{
		{"key": "counterparty", "label": "Контрагент", "type": "text"},
		{"key": "signed_at", "label": "Дата подписания", "type": "date"},
		{"key": "type", "label": "Тип договора", "type": "select", "options": []map[string]string{{"key": "supply", "label": "Поставка"}, {"key": "lease", "label": "Аренда"}}},
	} {
		w.must(http.StatusCreated, "POST", fields, f)
	}
	// Upper case and quotes: the full-text index matches words, ignoring case.
	add := func(title, text, counterparty, signed string) uuid.UUID {
		d := testkit.Decode[httpapi.Document](t, w.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+c.kb.String()+"/documents", map[string]any{
			"title": title, "text": text, "metadata": map[string]any{"counterparty": counterparty, "signed_at": signed, "type": "supply"},
		}))
		return w.ready(d.Id)
	}
	c.romashka24 = add("Ромашка 2024", textRomashka24, "ООО «РОМАШКА»", "2024-03-01")
	c.romashka23 = add("Ромашка 2023", textRomashka23, "ООО «Ромашка»", "2023-06-15")
	c.romashka22 = add("Ромашка 2022", textRomashka22, "ООО Ромашка", "2022-02-01")
	c.lyutik24 = add("Лютик 2024", textLyutik24, "АО Лютик", "2024-05-01")
	c.waitForIndexes("counterparty", "signed_at", "type")

	mini := testkit.Decode[httpapi.Model](t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-chat-mini", "type": "chat", "structured_output": true})).Id
	w.configure(map[string]any{"classification_model_id": mini, "categories": []map[string]any{
		withFilter(category("Текущие договоры", "Договоры, подписанные с 2024 года", c.kb), cond("signed_at", "gte", "2024-01-01")),
		withFilter(category("Архив", "Договоры, подписанные до 2024 года", c.kb), cond("signed_at", "lt", "2024-01-01")),
		withFilter(category("Будущие договоры", "Договоры, подписанные с 2030 года", c.kb), cond("signed_at", "gte", "2030-01-01")),
		category("Внутренние регламенты", "Командировки, отпуска и другие правила компании", c.regs),
		category("Все документы", "Вопросы и о договорах, и о регламентах", c.kb, c.regs),
	}}, c.kb, c.regs)
	return c
}

func cond(field, op string, value any) map[string]any {
	return map[string]any{"field": field, "op": op, "value": value}
}

func withFilter(c map[string]any, conds ...map[string]any) map[string]any {
	c["filter"] = conds
	return c
}

// waitForIndexes waits until the Knowledge Base's collection has a payload index for each key:
// they are created by a job after the Metadata Field.
func (c contracts) waitForIndexes(keys ...string) {
	c.t.Helper()
	testkit.Eventually(c.t, "payload indexes for "+strings.Join(keys, ", "), func() bool {
		indexed := c.indexed()
		for _, k := range keys {
			if !indexed[k] {
				return false
			}
		}
		return true
	})
}

// indexed are the Metadata Field keys with a payload index in the Knowledge Base's collection.
func (c contracts) indexed() map[string]bool {
	c.t.Helper()
	res, err := http.Get(c.app.QdrantURL + "/collections/kb_" + c.kb.String())
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Result struct {
			PayloadSchema map[string]json.RawMessage `json:"payload_schema"`
		}
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		c.t.Fatal(err)
	}
	keys := map[string]bool{}
	for k := range out.Result.PayloadSchema {
		keys[strings.TrimPrefix(k, "metadata.")] = true
	}
	return keys
}

// classification is a scripted Classification reply.
func classification(category, standalone string, filters ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"category": category, "standalone_question": standalone, "filters": append([]map[string]any{}, filters...)})
	return string(b)
}

func docsOf(cs []httpapi.RetrievedChunk) []uuid.UUID {
	var out []uuid.UUID
	for _, c := range cs {
		out = append(out, c.DocumentId)
	}
	return sorted(out...)
}

func sorted(ids ...uuid.UUID) []uuid.UUID {
	return slices.SortedFunc(slices.Values(ids), func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
}

func conds(cs []httpapi.MetadataCondition) string {
	var parts []string
	for _, c := range cs {
		parts = append(parts, fmt.Sprintf("%s %s %v", c.Field, c.Op, c.Value))
	}
	return strings.Join(parts, "; ")
}

func TestClassification_TheContractsExampleRetrievesOnlyTheDocumentsTheStaticAndExtractedFiltersMatch(t *testing.T) {
	t.Parallel()
	c := newContracts(t)
	const (
		q1, q2      = "какой срок оплаты в договорах с Ромашкой за 2024?", "а за 2023?"
		standalone1 = "Какой срок оплаты в договорах с Ромашкой за 2024?"
		standalone2 = "Какой срок оплаты в договорах с Ромашкой за 2023?"
	)

	// Invalid or unknown conditions are dropped; the rest filter, AND the Category's static filter.
	c.app.OpenAI.ScriptJSON(classification("Текущие договоры", standalone1,
		cond("counterparty", "contains", " ромашкой "), // any case; the index stems Russian endings
		cond("signed_at", "gte", "2024-01-01"), cond("signed_at", "lt", "2025-01-01"),
		cond("amount", "gt", 5),                 // no such field
		cond("type", "eq", "loan"),              // no such option
		cond("signed_at", "contains", "2024"),   // not an operator for dates
		cond("signed_at", "lte", "2024-02-30"),  // not a date
		cond("counterparty", "contains", "   "), // blank: uncertain
	))
	c.app.OpenAI.ScriptChat("30 дней [1].")
	first := c.previewIn(uuid.Nil, q1)
	if first.end == nil || first.end.Trace == nil || first.end.Trace.Classification == nil {
		t.Fatalf("want an answer with a trace, got %+v", first)
	}
	cl := first.end.Trace.Classification
	if got := docsOf(first.end.Trace.Chunks); !slices.Equal(got, []uuid.UUID{c.romashka24}) {
		t.Errorf("only Ромашка's 2024 contract should be retrieved, got %v (want %v)", got, c.romashka24)
	}
	if got, want := conds(cl.Filters), "counterparty contains ромашкой; signed_at gte 2024-01-01; signed_at lt 2025-01-01"; got != want {
		t.Errorf("extracted filters:\nwant %s\ngot  %s", want, got)
	}
	if got, want := conds(cl.StaticFilter), "signed_at gte 2024-01-01"; got != want {
		t.Errorf("static filter: want %s, got %s", want, got)
	}
	if cl.RetriedWithoutFilters || first.end.RetriedWithoutFilters {
		t.Errorf("something matched: no retry")
	}

	// The prompt shows the Knowledge Bases' Metadata Fields, and the schema asks for filters.
	req := requests(t, c.app.OpenAI.JSONRequests())[0]
	for _, want := range []string{"counterparty", "Контрагент", "signed_at", "date", "supply", "Поставка", "lease", "Аренда", "nominative"} {
		if !strings.Contains(req.text(), want) {
			t.Errorf("the Classification prompt should hold %q:\n%s", want, req.text())
		}
	}
	if s := string(req.ResponseFormat.JSONSchema.Schema); !strings.Contains(s, `"filters"`) || !strings.Contains(s, `"signed_at"`) {
		t.Errorf("the schema should ask for filters on the fields: %s", s)
	}

	// The follow-up switches to the archive: 2023 only, not 2022, not Лютик.
	c.app.OpenAI.ScriptJSON(classification("Архив", standalone2,
		cond("counterparty", "contains", "Ромашка"), cond("signed_at", "gte", "2023-01-01"), cond("signed_at", "lt", "2024-01-01")))
	c.app.OpenAI.ScriptChat("45 дней [1].")
	second := c.previewIn(first.start.ConversationId, q2)
	if second.end == nil || second.end.Trace == nil {
		t.Fatalf("want an answer to the follow-up, got %+v", second)
	}
	if got := docsOf(second.end.Trace.Chunks); !slices.Equal(got, []uuid.UUID{c.romashka23}) {
		t.Errorf("only Ромашка's 2023 contract should be retrieved, got %v (want %v)", got, c.romashka23)
	}
	if e := second.end; e.Category == nil || *e.Category != "Архив" || e.StandaloneQuestion == nil || *e.StandaloneQuestion != standalone2 {
		t.Errorf("the follow-up is classified into Архив with its Standalone Question, got %+v", e)
	}

	// The static filter alone: the archive's contracts, whatever the question names.
	c.app.OpenAI.ScriptJSON(classification("Архив", "Какой срок оплаты в архивных договорах?"))
	c.app.OpenAI.ScriptChat("45 и 60 дней [1][2].")
	third := c.previewIn(uuid.Nil, "какой срок оплаты в архивных договорах?")
	if got := docsOf(third.end.Trace.Chunks); !slices.Equal(got, sorted(c.romashka23, c.romashka22)) {
		t.Errorf("the archive's static filter keeps the contracts before 2024, got %v", got)
	}
}

func TestClassification_WhenTheExtractedFiltersFindNothingRetrievalIsRetriedWithTheStaticFilterOnly(t *testing.T) {
	t.Parallel()
	c := newContracts(t)

	// Nothing for Василёк: retried with the static filter, which finds the 2024 contracts.
	c.app.OpenAI.ScriptJSON(classification("Текущие договоры", "Какой срок оплаты в договорах с Васильком?", cond("counterparty", "contains", "Василёк")))
	c.app.OpenAI.ScriptChat("Таких договоров нет.")
	first := c.send(c.c, uuid.Nil, "какой срок оплаты в договорах с Васильком?")
	if first.end == nil || !first.end.RetriedWithoutFilters || first.end.NoContext {
		t.Fatalf("want an answer retrieved without the extracted filters, got %+v %+v", first.end, first.err)
	}
	conv := first.start.ConversationId
	msgs := c.log(conv).Messages
	tr := msgs[1].Trace
	if tr == nil || tr.Classification == nil || !tr.Classification.RetriedWithoutFilters || conds(tr.Classification.Filters) != "counterparty contains Василёк" {
		t.Fatalf("the logged trace flags the retry and keeps the extracted filters, got %+v", tr)
	}
	if got := docsOf(tr.Chunks); !slices.Equal(got, sorted(c.romashka24, c.lyutik24)) {
		t.Errorf("the retry keeps the static filter: the 2024 contracts, got %v", got)
	}
	if !c.logRow(conv).RetriedWithoutFilters {
		t.Errorf("the logs list flags the retry")
	}

	// Nothing even with the static filter alone: the not-found reply, with no chat call.
	chats := len(c.app.OpenAI.ChatRequests())
	c.app.OpenAI.ScriptJSON(classification("Будущие договоры", "Какой срок оплаты в договорах с Ромашкой за 2031?",
		cond("counterparty", "contains", "Ромашка"), cond("signed_at", "gte", "2031-01-01")))
	second := c.send(c.c, conv, "а за 2031?")
	if e := second.end; e == nil || !e.NoContext || !e.RetriedWithoutFilters || e.Answer != "В документах нет ответа на этот вопрос." {
		t.Fatalf("want the not-found reply after the retry, got %+v %+v", second.end, second.err)
	}
	if n := len(c.app.OpenAI.ChatRequests()); n != chats {
		t.Errorf("no chat call for the not-found reply: %d more", n-chats)
	}
	if m := c.log(conv).Messages[3]; !m.NoContext || m.Trace == nil || !m.Trace.Classification.RetriedWithoutFilters || len(m.Trace.Chunks) != 0 {
		t.Errorf("the answer is flagged no_context, with the retry: %+v", m)
	}

	// No extracted filters: nothing to retry without.
	c.app.OpenAI.ScriptJSON(classification("Будущие договоры", "Какие договоры подписаны после 2030 года?"))
	third := c.send(c.c, uuid.Nil, "какие договоры подписаны после 2030 года?")
	if e := third.end; e == nil || !e.NoContext || e.RetriedWithoutFilters {
		t.Errorf("want the not-found reply with no retry, got %+v", e)
	}
}

func TestUpdateApp_ACategorysStaticFilterIsCheckedAgainstItsKnowledgeBasesSchemas(t *testing.T) {
	t.Parallel()
	c := newContracts(t)
	res, b := c.app.Call(t, c.c, "PUT", "/api/apps/"+c.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": c.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "Нет ответа.", "knowledge_base_ids": []uuid.UUID{c.kb, c.regs},
		"categories": []map[string]any{
			withFilter(category("Договоры", "Договоры", c.kb),
				cond("signed_at", "gte", "2024-01-01"), // fine
				cond("amount", "gt", 5),                // no such field
				cond("title", "contains", "Ромашка"),   // System Fields don't filter answers
				cond("counterparty", "gte", "Ромашка"), // not an operator for text
				cond("signed_at", "lt", "2024-13-01"),  // not a date
				cond("signed_at", "lt", 2024),          // not a string
				cond("type", "eq", "loan"),             // no such option
				cond("counterparty", "contains", "  "), // blank
			),
			// Регламенты has no counterparty field.
			withFilter(category("Регламенты", "Регламенты", c.regs), cond("counterparty", "contains", "Ромашка")),
		},
	})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d %s", res.StatusCode, b)
	}
	var got []string
	for _, e := range testkit.Decode[httpapi.ValidationErrors](t, b).Errors {
		got = append(got, e.Field+" "+e.Code)
	}
	want := []string{
		"categories.0.filter.1.field unknown_field", "categories.0.filter.2.field unknown_field", "categories.0.filter.3.op invalid_option",
		"categories.0.filter.4.value invalid_date", "categories.0.filter.5.value invalid_type", "categories.0.filter.6.value invalid_option",
		"categories.0.filter.7.value required", "categories.1.filter.0.field unknown_field",
	}
	if !slices.Equal(got, want) {
		t.Errorf("want every filter error at once:\nwant %v\ngot  %v", want, got)
	}

	// A valid filter is saved, trimmed, and read back.
	app := c.configure(map[string]any{"categories": []map[string]any{
		withFilter(category("Договоры", "Договоры", c.kb), cond("counterparty", "contains", "  Ромашка "), cond("type", "eq", "supply")),
		category("Регламенты", "Регламенты", c.regs),
	}}, c.kb, c.regs)
	if got := conds(app.Categories[0].Filter); got != "counterparty contains Ромашка; type eq supply" {
		t.Errorf("saved filter: %s", got)
	}
	if app.Categories[1].Filter == nil || len(app.Categories[1].Filter) != 0 {
		t.Errorf("no filter is an empty list: %#v", app.Categories[1].Filter)
	}
}

func TestClassification_AnExtractedConditionLeavesOutTheKnowledgeBasesWithoutItsFieldUntilTheRetry(t *testing.T) {
	t.Parallel()
	c := newContracts(t)
	const q = "какой срок оплаты в договорах с Ромашкой?"

	// Регламенты has no counterparty: it is not searched, so its Chunk cannot crowd the answer.
	c.app.OpenAI.ScriptJSON(classification("Все документы", "Какой срок оплаты в договорах с Ромашкой?", cond("counterparty", "contains", "Ромашка")))
	c.app.OpenAI.ScriptChat("30 дней [1].")
	a := c.previewIn(uuid.Nil, q)
	if a.end == nil || a.end.Trace == nil {
		t.Fatalf("want an answer, got %+v", a)
	}
	if got := docsOf(a.end.Trace.Chunks); !slices.Equal(got, sorted(c.romashka24, c.romashka23, c.romashka22)) || a.end.RetriedWithoutFilters {
		t.Errorf("only Ромашка's contracts, with no retry: got %v", got)
	}

	// Nothing for Василёк: the retry without extracted filters brings Регламенты back.
	c.app.OpenAI.ScriptJSON(classification("Все документы", "Какой срок оплаты в договорах с Васильком?", cond("counterparty", "contains", "Василёк")))
	c.app.OpenAI.ScriptChat("Не найдено.")
	b := c.previewIn(uuid.Nil, "какой срок оплаты в договорах с Васильком?")
	if b.end == nil || b.end.Trace == nil || !b.end.RetriedWithoutFilters {
		t.Fatalf("want a retried answer, got %+v", b)
	}
	if !slices.Contains(kbsOf(b.end.Trace.Chunks), c.regs) {
		t.Errorf("the retry searches Регламенты again: %v", kbsOf(b.end.Trace.Chunks))
	}
}

func TestMetadataFields_AFieldOrOptionACategoryFilterUsesCannotBeRemoved(t *testing.T) {
	t.Parallel()
	c := newContracts(t)
	fields := "/api/knowledge-bases/" + c.kb.String() + "/metadata-fields/"

	res, b := c.app.Call(t, c.c, "DELETE", fields+"signed_at", nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("deleting a field Category filters use: want 409, got %d %s", res.StatusCode, b)
	}
	e := testkit.Decode[httpapi.Error](t, b).Error
	var used []string
	for _, u := range deref(e.UsedBy) {
		if u.Kind != "category" || u.Id != c.appID {
			t.Errorf("want the App's Categories in used_by, got %+v", u)
		}
		used = append(used, u.Name)
	}
	if want := []string{"Юрбот / Текущие договоры", "Юрбот / Архив", "Юрбот / Будущие договоры"}; e.Code != "in_use" || !slices.Equal(used, want) {
		t.Errorf("want in_use naming %v, got %s %v", want, e.Code, used)
	}
	c.must(http.StatusNoContent, "DELETE", fields+"counterparty", nil) // no filter uses it

	// An option a filter uses cannot be removed; once the filter is gone, it can.
	cats := []map[string]any{withFilter(category("Аренда", "Договоры аренды", c.kb), cond("type", "eq", "lease"))}
	c.configure(map[string]any{"categories": cats}, c.kb, c.regs)
	onlySupply := map[string]any{"label": "Тип договора", "type": "select", "required": false, "options": []map[string]string{{"key": "supply", "label": "Поставка"}}}
	if res, b := c.app.Call(t, c.c, "PUT", fields+"type", onlySupply); res.StatusCode != http.StatusConflict || !strings.Contains(string(b), "Юрбот / Аренда") {
		t.Errorf("removing an option a filter uses: want 409 naming the Category, got %d %s", res.StatusCode, b)
	}
	c.configure(map[string]any{"categories": []map[string]any{category("Аренда", "Договоры аренды", c.kb)}}, c.kb, c.regs)
	c.must(http.StatusOK, "PUT", fields+"type", onlySupply)
}

func TestMetadataFields_AFieldWithoutAPayloadIndexGetsOneAtStartup(t *testing.T) {
	t.Parallel()
	c := newContracts(t)
	req, _ := http.NewRequest("DELETE", c.app.QdrantURL+"/collections/kb_"+c.kb.String()+"/index/metadata.counterparty?wait=true", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if c.indexed()["counterparty"] {
		t.Fatal("the index should be gone")
	}
	c.app = c.app.Restart(t)
	c.waitForIndexes("counterparty", "signed_at", "type")
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}
