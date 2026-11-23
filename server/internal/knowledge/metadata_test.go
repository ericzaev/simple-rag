package knowledge_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// contractFields is the spec's contracts example: counterparty (text, required), signed_at
// (date), type (select), plus the other types.
var contractFields = []map[string]any{
	{"key": "counterparty", "label": "Контрагент", "type": "text", "required": true},
	{"key": "signed_at", "label": "Дата подписания", "type": "date"},
	{"key": "type", "label": "Тип", "type": "select", "options": []map[string]string{{"key": "supply", "label": "Поставка"}, {"key": "services", "label": "Услуги"}}},
	{"key": "regions", "label": "Регионы", "type": "multi_select", "options": []map[string]string{{"key": "msk", "label": "Москва"}, {"key": "spb", "label": "Санкт-Петербург"}}},
	{"key": "amount", "label": "Сумма", "type": "number"},
	{"key": "signed", "label": "Подписан", "type": "boolean"},
}

func (c client) addField(kbID uuid.UUID, f map[string]any) httpapi.MetadataField {
	c.t.Helper()
	return testkit.Decode[httpapi.MetadataField](c.t, c.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+kbID.String()+"/metadata-fields", f))
}

func (c client) contractsKB() httpapi.KnowledgeBase {
	c.t.Helper()
	kb := c.createKB(kbBody("Договоры", c.embeddingModel(map[string]any{})))
	for _, f := range contractFields {
		c.addField(kb.Id, f)
	}
	return kb
}

func (c client) addTextWith(kbID uuid.UUID, title, text string, metadata map[string]any) httpapi.Document {
	c.t.Helper()
	return testkit.Decode[httpapi.Document](c.t, c.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+kbID.String()+"/documents",
		map[string]any{"title": title, "text": text, "metadata": metadata}))
}

func (c client) patchMetadata(docID uuid.UUID, metadata map[string]any) httpapi.Document {
	c.t.Helper()
	return testkit.Decode[httpapi.Document](c.t, c.must(http.StatusOK, "PATCH", "/api/documents/"+docID.String(), map[string]any{"metadata": metadata}))
}

// uploadWith uploads a file with a metadata part before it, as the upload form does.
func (c client) uploadWith(kbID uuid.UUID, name string, data []byte, metadata string) (int, []byte) {
	c.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("metadata", metadata); err != nil {
		c.t.Fatal(err)
	}
	w, _ := mw.CreateFormFile("file", name)
	w.Write(data)
	mw.Close()
	res, err := c.c.Post(c.app.URL+"/api/knowledge-bases/"+kbID.String()+"/documents/upload", mw.FormDataContentType(), &body)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var b bytes.Buffer
	b.ReadFrom(res.Body)
	return res.StatusCode, b.Bytes()
}

// payloads returns the metadata payload of each of the Document's vectors.
func (c client) payloads(kbID, docID uuid.UUID) []map[string]any {
	c.t.Helper()
	status, b := c.qdrant("POST", "/collections/kb_"+kbID.String()+"/points/scroll", map[string]any{
		"limit": 100, "with_payload": true,
		"filter": map[string]any{"must": []any{map[string]any{"key": "document_id", "match": map[string]any{"value": docID}}}},
	})
	if status != http.StatusOK {
		c.t.Fatalf("scrolling points: %d %s", status, b)
	}
	var out []map[string]any
	for _, p := range testkit.Decode[struct {
		Result struct {
			Points []struct {
				Payload struct {
					Metadata map[string]any `json:"metadata"`
				} `json:"payload"`
			} `json:"points"`
		} `json:"result"`
	}](c.t, b).Result.Points {
		out = append(out, p.Payload.Metadata)
	}
	return out
}

// waitPayload waits until every vector of the Document carries want as its metadata.
func (c client) waitPayload(kbID, docID uuid.UUID, want map[string]any) {
	c.t.Helper()
	wantJSON, _ := json.Marshal(want)
	testkit.Eventually(c.t, "the vector payload carries "+string(wantJSON), func() bool {
		ps := c.payloads(kbID, docID)
		return len(ps) > 0 && !slices.ContainsFunc(ps, func(p map[string]any) bool {
			got, _ := json.Marshal(p)
			return string(got) != string(wantJSON)
		})
	})
}

func TestMetadataFields_HaveAnImmutableKeyAndTypeAChangeableLabelAndOptionsWithImmutableKeys(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	base := "/api/knowledge-bases/" + kb.Id.String() + "/metadata-fields"

	got := testkit.Decode[httpapi.MetadataFieldList](t, a.must(http.StatusOK, "GET", base, nil)).Items
	var keys []string
	for _, f := range got {
		keys = append(keys, f.Key)
	}
	if !slices.Equal(keys, []string{"counterparty", "signed_at", "type", "regions", "amount", "signed"}) {
		t.Fatalf("fields are listed in the order they were added: %v", keys)
	}
	if f := got[2]; f.Label != "Тип" || f.Type != "select" || f.Required || len(f.Options) != 2 || f.Options[0] != (httpapi.MetadataOption{Key: "supply", Label: "Поставка"}) {
		t.Errorf("select field: %+v", f)
	}
	if f := got[0]; !f.Required || f.Type != "text" || len(f.Options) != 0 {
		t.Errorf("required text field: %+v", f)
	}

	// The label and option labels change; the option keys stay.
	upd := testkit.Decode[httpapi.MetadataField](t, a.must(http.StatusOK, "PUT", base+"/type", map[string]any{
		"label": "Вид договора", "type": "select", "required": false,
		"options": []map[string]string{{"key": "supply", "label": "Договор поставки"}, {"key": "services", "label": "Услуги"}, {"key": "lease", "label": "Аренда"}},
	}))
	if upd.Key != "type" || upd.Label != "Вид договора" || len(upd.Options) != 3 || upd.Options[0].Label != "Договор поставки" || upd.Options[2].Key != "lease" {
		t.Errorf("update: %+v", upd)
	}

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   map[string]any
		want   map[string]string
	}{
		{"System Field keys are reserved", "POST", base, map[string]any{"key": "title", "label": "Название", "type": "text"}, map[string]string{"key": "reserved"}},
		{"external_id is reserved", "POST", base, map[string]any{"key": "external_id", "label": "X", "type": "text"}, map[string]string{"key": "reserved"}},
		{"keys are latin", "POST", base, map[string]any{"key": "Контрагент", "label": "X", "type": "text"}, map[string]string{"key": "invalid_format"}},
		{"a key is used once", "POST", base, map[string]any{"key": "amount", "label": "Сумма 2", "type": "number"}, map[string]string{"key": "taken"}},
		{"blank label", "POST", base, map[string]any{"key": "x", "label": " ", "type": "text"}, map[string]string{"label": "required"}},
		{"unknown type", "POST", base, map[string]any{"key": "x", "label": "X", "type": "money"}, map[string]string{"type": "invalid_option"}},
		{"select needs options", "POST", base, map[string]any{"key": "kind", "label": "Вид", "type": "select"}, map[string]string{"options": "required"}},
		{"only select takes options", "POST", base, map[string]any{"key": "note", "label": "Заметка", "type": "text", "options": []map[string]string{{"key": "a", "label": "A"}}}, map[string]string{"options": "not_applicable"}},
		{"option keys are latin and unique", "POST", base, map[string]any{"key": "kind", "label": "Вид", "type": "select", "options": []map[string]string{{"key": "a", "label": "A"}, {"key": "a", "label": "B"}, {"key": "b", "label": " "}}},
			map[string]string{"options.1.key": "taken", "options.2.label": "required"}},
		{"the type cannot change", "PUT", base + "/amount", map[string]any{"label": "Сумма", "type": "text", "required": false}, map[string]string{"type": "immutable"}},
		{"the key cannot change", "PUT", base + "/amount", map[string]any{"key": "sum", "label": "Сумма", "type": "number", "required": false}, map[string]string{"key": "unknown_field"}},
	} {
		status, b := a.call(tc.method, tc.path, tc.body)
		if status != http.StatusUnprocessableEntity || !maps.Equal(fieldCodes(t, b), tc.want) {
			t.Errorf("%s: want 422 %v, got %d %s", tc.name, tc.want, status, b)
		}
	}
	if status, b := a.call("PUT", base+"/nope", map[string]any{"label": "X", "type": "text", "required": false}); status != http.StatusNotFound {
		t.Errorf("unknown field: want 404, got %d %s", status, b)
	}
	if status, _ := a.call("GET", "/api/knowledge-bases/"+uuid.NewString()+"/metadata-fields", nil); status != http.StatusNotFound {
		t.Errorf("unknown Knowledge Base: want 404, got %d", status)
	}
	a.must(http.StatusNoContent, "DELETE", base+"/signed", nil)
	if n := len(testkit.Decode[httpapi.MetadataFieldList](t, a.must(http.StatusOK, "GET", base, nil)).Items); n != 5 {
		t.Errorf("a deleted field is gone, %d left", n)
	}
	a.must(http.StatusNotFound, "DELETE", base+"/signed", nil)
}

func TestMetadata_IsCheckedAgainstTheSchemaWithEveryErrorAtOnce(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	bad := map[string]any{
		"counterparty": nil, "signed_at": "2024-02-30", "type": "lease", "regions": []any{"msk", "kzn"},
		"amount": "100", "signed": "yes", "colour": "red", "title": "Другое название",
	}
	want := map[string]string{
		"metadata.signed_at": "invalid_date", "metadata.type": "invalid_option",
		"metadata.regions": "invalid_option", "metadata.amount": "invalid_type", "metadata.signed": "invalid_type",
		"metadata.colour": "unknown_field", "metadata.title": "unknown_field",
	}
	docs := "/api/knowledge-bases/" + kb.Id.String() + "/documents"
	withTitle := maps.Clone(want)
	withTitle["title"] = "required"
	status, b := a.call("POST", docs, map[string]any{"title": " ", "text": "текст", "metadata": bad})
	if status != http.StatusUnprocessableEntity || !maps.Equal(fieldCodes(t, b), withTitle) {
		t.Errorf("raw text: want 422 %v, got %d %s", withTitle, status, b)
	}

	metaJSON, _ := json.Marshal(bad)
	if status, b := a.uploadWith(kb.Id, "contract.txt", []byte("Договор поставки"), string(metaJSON)); status != http.StatusUnprocessableEntity || !maps.Equal(fieldCodes(t, b), want) {
		t.Errorf("upload: want 422 %v, got %d %s", want, status, b)
	}
	for _, meta := range []string{`["not an object"]`, `{"counterparty": "Ромашка"}{"type": "supply"}`} {
		if status, b := a.uploadWith(kb.Id, "contract.txt", []byte("Договор поставки"), meta); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["metadata"] != "invalid_format" {
			t.Errorf("upload with metadata %s: want 422 invalid_format, got %d %s", meta, status, b)
		}
	}
	if n := len(testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", docs, nil)).Items); n != 0 {
		t.Fatalf("nothing is created: %d Documents", n)
	}

	doc := a.addTextWith(kb.Id, "Договор", "Договор поставки", map[string]any{"counterparty": "  Ромашка ", "amount": 1500.5, "regions": []any{"spb", "msk", "spb"}, "signed": true})
	if wantMeta := map[string]any{"counterparty": "Ромашка", "amount": 1500.5, "regions": []any{"spb", "msk"}, "signed": true}; !jsonEqual(doc.Metadata, wantMeta) {
		t.Errorf("values are stored cleaned up: want %v, got %v", wantMeta, doc.Metadata)
	}
	if status, b := a.call("PATCH", "/api/documents/"+doc.Id.String(), map[string]any{"metadata": map[string]any{"signed_at": "0000-05-01"}}); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["metadata.signed_at"] != "invalid_date" {
		t.Errorf("year 0, which Postgres cannot hold: want 422 invalid_date, got %d %s", status, b)
	}
	status, b = a.call("PATCH", "/api/documents/"+doc.Id.String(), map[string]any{"metadata": bad})
	if status != http.StatusUnprocessableEntity || !maps.Equal(fieldCodes(t, b), want) {
		t.Errorf("patch: want 422 %v, got %d %s", want, status, b)
	}
	if got := a.document(doc.Id); !jsonEqual(got.Metadata, doc.Metadata) {
		t.Errorf("a refused patch changes nothing: %v", got.Metadata)
	}
	if doc.ExternalId != nil || doc.FileName != nil {
		t.Errorf("System Fields of a raw-text Document: %+v", doc)
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestMetadata_ADocumentMissingARequiredValueIsNotIndexedUntilItIsFilled(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()

	text := a.addTextWith(kb.Id, "Договор 1", "Срок оплаты тридцать дней", map[string]any{"type": "supply"})
	file := testkit.Decode[httpapi.Document](t, func() []byte {
		status, b := a.uploadWith(kb.Id, "contract.md", []byte("# Договор аренды\n\nАренда склада"), `{"signed_at": "2024-03-01"}`)
		if status != http.StatusAccepted {
			t.Fatalf("upload: %d %s", status, b)
		}
		return b
	}())
	for _, d := range []httpapi.Document{text, file} {
		if d.Status != "needs_metadata" {
			t.Errorf("%s: a Document without a required value waits: %s", d.Title, d.Status)
		}
	}
	// A complete upload goes straight on.
	status, b := a.uploadWith(kb.Id, "complete.txt", []byte("Поставка угля"), `{"counterparty": "Ромашка", "type": "supply"}`)
	if status != http.StatusAccepted {
		t.Fatalf("upload: %d %s", status, b)
	}
	complete := a.waitStatus(testkit.Decode[httpapi.Document](t, b).Id, "ready")
	a.waitPayload(kb.Id, complete.Id, map[string]any{"counterparty": "Ромашка", "type": "supply"})

	needs := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?status=needs_metadata", nil)).Items
	if len(needs) != 2 {
		t.Errorf("the list shows the two Documents that need Metadata: %+v", needs)
	}
	for _, d := range []httpapi.Document{text, file} {
		if got := a.document(d.Id); got.Status != "needs_metadata" || got.ChunkCount != 0 || a.pointCount(kb.Id, d.Id) != 0 {
			t.Errorf("%s: never indexed while it waits: %+v", d.Title, got)
		}
	}
	if slices.ContainsFunc(a.app.OpenAI.EmbeddingInputs(), func(s string) bool { return s == "Срок оплаты тридцать дней" }) {
		t.Error("a waiting Document is not embedded")
	}

	// Filling an optional value is not enough; filling the required one releases it.
	if got := a.patchMetadata(text.Id, map[string]any{"amount": 10}); got.Status != "needs_metadata" {
		t.Errorf("still missing counterparty: %s", got.Status)
	}
	if got := a.patchMetadata(text.Id, map[string]any{"counterparty": "Ромашка"}); got.Status != "queued" {
		t.Errorf("filled: queued for indexing, got %s", got.Status)
	}
	a.waitStatus(text.Id, "ready")
	a.waitPayload(kb.Id, text.Id, map[string]any{"amount": 10, "counterparty": "Ромашка", "type": "supply"})
	a.patchMetadata(file.Id, map[string]any{"counterparty": "Лютик"})
	if got := a.waitStatus(file.Id, "ready"); got.ChunkCount == 0 || a.text(file.Id) == "" {
		t.Errorf("the upload is extracted and indexed once filled: %+v", got)
	}
	// Removing a required value takes the Document out of search until it is filled again.
	if got := a.patchMetadata(text.Id, map[string]any{"counterparty": nil}); got.Status != "needs_metadata" || got.ChunkCount == 0 {
		t.Errorf("a removed required value holds the Document back, keeping its Chunks: %+v", got)
	}
	embedded := len(a.app.OpenAI.EmbeddingInputs())
	if got := a.patchMetadata(text.Id, map[string]any{"counterparty": "Ромашка"}); got.Status != "ready" {
		t.Errorf("filled again: ready at once, got %s", got.Status)
	}
	if n := len(a.app.OpenAI.EmbeddingInputs()); n != embedded {
		t.Errorf("no re-embedding, got %d more inputs", n-embedded)
	}
}

func TestMetadata_AnAudioDocumentIsTranscribedThenWaitsForItsRequiredValues(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(0)
	a.addField(kb.Id, map[string]any{"key": "speaker", "label": "Спикер", "type": "text", "required": true})
	a.app.OpenAI.SetTranscript("Совещание о бюджете")

	d := a.mustUpload(kb.Id, "meeting.mp3", []byte("audio bytes"))
	if d.Status != "queued" {
		t.Errorf("audio is transcribed whatever its Metadata: %s", d.Status)
	}
	a.waitStatus(d.Id, "needs_metadata")
	if len(a.app.OpenAI.Transcriptions()) != 1 || a.pointCount(kb.Id, d.Id) != 0 {
		t.Errorf("transcribed once and not indexed")
	}
	a.patchMetadata(d.Id, map[string]any{"speaker": "Иванов"})
	a.waitStatus(d.Id, "ready")
	if got := a.text(d.Id); got != "Совещание о бюджете" || len(a.app.OpenAI.Transcriptions()) != 1 {
		t.Errorf("indexed from the Transcript without transcribing again: %q", got)
	}
}

func TestMetadataFields_ARequiredFieldHoldsBackReadyDocumentsAndFillingItReleasesThemWithoutReembedding(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Договоры", a.embeddingModel(map[string]any{})))
	d1 := a.waitStatus(a.addText(kb.Id, "Договор 1", "Поставка угля").Id, "ready")
	d2 := a.waitStatus(a.addText(kb.Id, "Договор 2", "Поставка нефти").Id, "ready")
	embedded := len(a.app.OpenAI.EmbeddingInputs())
	base := "/api/knowledge-bases/" + kb.Id.String() + "/metadata-fields"

	a.addField(kb.Id, map[string]any{"key": "counterparty", "label": "Контрагент", "type": "text", "required": true})
	for _, d := range []httpapi.Document{d1, d2} {
		if got := a.document(d.Id); got.Status != "needs_metadata" || got.ChunkCount != d.ChunkCount || a.pointCount(kb.Id, d.Id) != d.ChunkCount {
			t.Errorf("%s: held back, its Chunks and vectors kept: %+v", d.Title, got)
		}
	}
	if got := a.patchMetadata(d1.Id, map[string]any{"counterparty": "Ромашка"}); got.Status != "ready" {
		t.Errorf("filled: ready again at once, got %s", got.Status)
	}
	a.waitPayload(kb.Id, d1.Id, map[string]any{"counterparty": "Ромашка"})

	// Optional again: the other one is released too; required again: d2 waits once more.
	a.must(http.StatusOK, "PUT", base+"/counterparty", map[string]any{"label": "Контрагент", "type": "text", "required": false})
	if got := a.document(d2.Id); got.Status != "ready" {
		t.Errorf("made optional: released, got %s", got.Status)
	}
	a.must(http.StatusOK, "PUT", base+"/counterparty", map[string]any{"label": "Контрагент", "type": "text", "required": true})
	if a.document(d1.Id).Status != "ready" || a.document(d2.Id).Status != "needs_metadata" {
		t.Errorf("made required: only the Document without a value waits")
	}
	a.must(http.StatusNoContent, "DELETE", base+"/counterparty", nil)
	if got := a.document(d2.Id); got.Status != "ready" {
		t.Errorf("deleted: released, got %s", got.Status)
	}
	if got := a.document(d1.Id); len(got.Metadata) != 0 {
		t.Errorf("deleting a field deletes its values: %v", got.Metadata)
	}
	a.waitPayload(kb.Id, d1.Id, map[string]any{})
	if n := len(a.app.OpenAI.EmbeddingInputs()); n != embedded {
		t.Errorf("schema and Metadata changes never re-embed: %d more embedding inputs", n-embedded)
	}
}

func TestMetadata_ChangesUpdateTheVectorPayloadWithoutReembedding(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	doc := a.waitStatus(a.addTextWith(kb.Id, "Договор", "Поставка угля", map[string]any{"counterparty": "Ромашка", "type": "supply", "regions": []any{"msk"}}).Id, "ready")
	a.waitPayload(kb.Id, doc.Id, map[string]any{"counterparty": "Ромашка", "regions": []any{"msk"}, "type": "supply"})
	embedded := len(a.app.OpenAI.EmbeddingInputs())

	got := a.patchMetadata(doc.Id, map[string]any{"type": nil, "signed_at": "2024-05-01", "amount": 7})
	if !jsonEqual(got.Metadata, map[string]any{"amount": 7, "counterparty": "Ромашка", "regions": []any{"msk"}, "signed_at": "2024-05-01"}) || got.Status != "ready" {
		t.Errorf("merge patch: null removes, keys not sent stay: %+v", got)
	}
	a.waitPayload(kb.Id, doc.Id, map[string]any{"amount": 7, "counterparty": "Ромашка", "regions": []any{"msk"}, "signed_at": "2024-05-01"})

	a.must(http.StatusNoContent, "DELETE", "/api/knowledge-bases/"+kb.Id.String()+"/metadata-fields/regions", nil)
	a.waitPayload(kb.Id, doc.Id, map[string]any{"amount": 7, "counterparty": "Ромашка", "signed_at": "2024-05-01"})
	if n := len(a.app.OpenAI.EmbeddingInputs()); n != embedded {
		t.Errorf("no embedding calls for Metadata or schema changes, got %d more inputs", n-embedded)
	}
}

func TestMetadataFields_RemovingAnOptionInUseIsRefused(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	a.addTextWith(kb.Id, "Договор", "Поставка", map[string]any{"counterparty": "Ромашка", "regions": []any{"spb"}, "type": "services"})
	base := "/api/knowledge-bases/" + kb.Id.String() + "/metadata-fields/"

	status, b := a.call("PUT", base+"regions", map[string]any{"label": "Регионы", "type": "multi_select", "required": false, "options": []map[string]string{{"key": "msk", "label": "Москва"}}})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["options.spb"] != "in_use" {
		t.Errorf("multi_select option in use: want 422 options.spb in_use, got %d %s", status, b)
	}
	status, b = a.call("PUT", base+"type", map[string]any{"label": "Тип", "type": "select", "required": false, "options": []map[string]string{{"key": "supply", "label": "Поставка"}}})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["options.services"] != "in_use" {
		t.Errorf("select option in use: want 422 options.services in_use, got %d %s", status, b)
	}
	f := testkit.Decode[httpapi.MetadataField](t, a.must(http.StatusOK, "PUT", base+"regions", map[string]any{"label": "Регионы", "type": "multi_select", "required": false, "options": []map[string]string{{"key": "spb", "label": "Петербург"}}}))
	if len(f.Options) != 1 || f.Options[0].Key != "spb" {
		t.Errorf("an unused option can go: %+v", f.Options)
	}
}

func TestDocuments_ListFiltersByStatusMetadataAndSystemFieldsAndBulkUpdatesMetadata(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	add := func(title string, m map[string]any) uuid.UUID {
		return a.addTextWith(kb.Id, title, "Текст "+title, m).Id
	}
	coal := add("Поставка угля", map[string]any{"counterparty": "ООО Ромашка", "signed_at": "2023-11-20", "type": "supply", "regions": []any{"msk", "spb"}, "amount": 100, "signed": true})
	oil := add("Поставка нефти", map[string]any{"counterparty": "Лютик", "signed_at": "2024-02-01", "type": "supply", "regions": []any{"spb"}, "amount": 2500.5, "signed": false})
	cleaning := add("Уборка", map[string]any{"counterparty": "ромашка плюс", "signed_at": "2024-07-15", "type": "services"})
	draft := add("Черновик", map[string]any{"type": "services"}) // needs_metadata
	for _, id := range []uuid.UUID{coal, oil, cleaning} {
		a.waitStatus(id, "ready")
	}

	list := func(query ...string) []uuid.UUID {
		t.Helper()
		v := url.Values{"filter": query}
		var ids []uuid.UUID
		for _, d := range testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?"+v.Encode(), nil)).Items {
			ids = append(ids, d.Id)
		}
		return ids
	}
	past := "2000-01-01"
	for _, tc := range []struct {
		filters []string
		want    []uuid.UUID
	}{
		{[]string{"type:eq:supply"}, []uuid.UUID{coal, oil}},
		{[]string{"type:eq:services"}, []uuid.UUID{cleaning, draft}},
		{[]string{"regions:eq:spb"}, []uuid.UUID{coal, oil}},
		{[]string{"regions:eq:msk"}, []uuid.UUID{coal}},
		{[]string{"counterparty:contains:РОМАШКА"}, []uuid.UUID{coal, cleaning}},
		{[]string{"counterparty:eq:Лютик"}, []uuid.UUID{oil}},
		{[]string{"counterparty:eq: Лютик "}, []uuid.UUID{oil}},
		{[]string{"signed_at:gte:2024-01-01"}, []uuid.UUID{oil, cleaning}},
		{[]string{"signed_at:gte:2024-01-01", "signed_at:lt:2024-03-01"}, []uuid.UUID{oil}},
		{[]string{"signed_at:eq:2023-11-20"}, []uuid.UUID{coal}},
		{[]string{"amount:gt:100"}, []uuid.UUID{oil}},
		{[]string{"amount:lte:100"}, []uuid.UUID{coal}},
		{[]string{"amount:eq:2500.5"}, []uuid.UUID{oil}},
		{[]string{"amount:lt:0x1p7"}, []uuid.UUID{coal}}, // Go's number forms are bound as the number
		{[]string{"signed:eq:false"}, []uuid.UUID{oil}},
		{[]string{"type:eq:supply", "counterparty:contains:ромаш"}, []uuid.UUID{coal}},
		{[]string{"title:contains:поставка"}, []uuid.UUID{coal, oil}},
		{[]string{"title:eq:Уборка"}, []uuid.UUID{cleaning}},
		{[]string{"title:contains:%"}, nil},
		{[]string{"filename:contains:txt"}, nil},
		{[]string{"created_at:gte:" + past}, []uuid.UUID{coal, oil, cleaning, draft}},
		{[]string{"updated_at:lt:" + past}, nil},
	} {
		if got := list(tc.filters...); !slices.Equal(got, tc.want) {
			t.Errorf("%v: want %v, got %v", tc.filters, tc.want, got)
		}
	}
	if got := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?status=ready&filter=type:eq:services", nil)).Items; len(got) != 1 || got[0].Id != cleaning {
		t.Errorf("status and filters combine: %+v", got)
	}
	for filter, want := range map[string]string{
		"colour:eq:red":             "unknown_field",
		"type:eq:lease":             "invalid_option",
		"type:contains:sup":         "invalid_option",
		"amount:gt:many":            "invalid_type",
		"signed_at:gte:yesterday":   "invalid_date",
		"created_at:gte:2024-13-01": "invalid_date",
		"signed_at:gte:0000-01-01":  "invalid_date", // Postgres has no year 0
		"signed:eq:yes":             "invalid_type",
		"type":                      "invalid_format",
	} {
		status, b := a.call("GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?filter="+url.QueryEscape(filter), nil)
		if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["filter"] != want {
			t.Errorf("%s: want 422 filter %s, got %d %s", filter, want, status, b)
		}
	}

	search := func(query string) []uuid.UUID {
		t.Helper()
		var ids []uuid.UUID
		for _, d := range testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?"+query, nil)).Items {
			ids = append(ids, d.Id)
		}
		return ids
	}
	for query, want := range map[string][]uuid.UUID{
		"q=" + url.QueryEscape(" ромашка "):                          {coal, cleaning}, // a text Metadata value
		"q=" + url.QueryEscape("ПОСТАВКА"):                           {coal, oil},      // the title
		"q=" + url.QueryEscape("ромашка") + "&filter=type:eq:supply": {coal},
		"q=" + url.QueryEscape("supply"):                             nil, // select values are not searched
		"q=" + url.QueryEscape("%"):                                  nil,
	} {
		if got := search(query); !slices.Equal(got, want) {
			t.Errorf("%s: want %v, got %v", query, want, got)
		}
	}
	// Days are counted in tz: UTC+14 and UTC-12 are always on different dates, and the
	// Documents were created today in both.
	for _, zone := range []string{"Pacific/Kiritimati", "Etc/GMT+12"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		day := time.Now().In(loc).Format(time.DateOnly)
		if got := search("tz=" + url.QueryEscape(zone) + "&filter=created_at:eq:" + day); len(got) != 4 {
			t.Errorf("created today in %s (%s): want all 4, got %v", zone, day, got)
		}
	}
	if status, b := a.call("GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?tz=Mars/Olympus", nil); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["tz"] != "invalid_option" {
		t.Errorf("unknown tz: want 422, got %d %s", status, b)
	}

	// Bulk: one field's value on several Documents, all or nothing.
	bulk := "/api/knowledge-bases/" + kb.Id.String() + "/documents"
	status, b := a.call("PATCH", bulk, map[string]any{"document_ids": []uuid.UUID{coal, uuid.New()}, "metadata": map[string]any{"type": "services"}})
	if status != http.StatusUnprocessableEntity || !maps.Equal(fieldCodes(t, b), map[string]string{"document_ids.1": "not_found"}) {
		t.Errorf("an id of another Knowledge Base: want 422 document_ids.1 not_found, got %d %s", status, b)
	}
	status, b = a.call("PATCH", bulk, map[string]any{"document_ids": []uuid.UUID{coal, oil}, "metadata": map[string]any{"type": "lease"}})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["metadata.type"] != "invalid_option" {
		t.Errorf("an invalid value: want 422, got %d %s", status, b)
	}
	if got := list("type:eq:supply"); !slices.Equal(got, []uuid.UUID{coal, oil}) {
		t.Fatalf("a refused bulk update changes nothing: %v", got)
	}
	updated := testkit.Decode[httpapi.DocumentList](t, a.must(http.StatusOK, "PATCH", bulk, map[string]any{"document_ids": []uuid.UUID{draft, coal}, "metadata": map[string]any{"counterparty": "Василёк"}})).Items
	if len(updated) != 2 || updated[0].Id != draft || updated[1].Id != coal || updated[0].Metadata["counterparty"] != "Василёк" || updated[1].Metadata["type"] != "supply" {
		t.Errorf("bulk update returns the Documents in the order asked: %+v", updated)
	}
	a.waitStatus(draft, "ready")
	a.waitPayload(kb.Id, coal, map[string]any{"amount": 100, "counterparty": "Василёк", "regions": []any{"msk", "spb"}, "signed": true, "signed_at": "2023-11-20", "type": "supply"})
}

func TestIndexJob_ARequiredFieldAddedMidIndexingEndsNeedsMetadataWithItsVectors(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Договоры", a.embeddingModel(map[string]any{})))
	release := a.app.OpenAI.HoldEmbeddings()
	doc := a.addText(kb.Id, "Договор", "Поставка угля")
	a.waitStatus(doc.Id, "indexing")
	a.addField(kb.Id, map[string]any{"key": "counterparty", "label": "Контрагент", "type": "text", "required": true})
	if got := a.document(doc.Id); got.Status != "indexing" {
		t.Errorf("a schema change leaves a Document being indexed alone: %s", got.Status)
	}
	release()
	got := a.waitStatus(doc.Id, "needs_metadata")
	if got.ChunkCount == 0 || a.pointCount(kb.Id, doc.Id) != got.ChunkCount {
		t.Fatalf("it ends held back with every vector: %d Chunks, %d vectors", got.ChunkCount, a.pointCount(kb.Id, doc.Id))
	}
	embedded := len(a.app.OpenAI.EmbeddingInputs())
	if got := a.patchMetadata(doc.Id, map[string]any{"counterparty": "Ромашка"}); got.Status != "ready" {
		t.Errorf("filled: ready at once, got %s", got.Status)
	}
	a.waitPayload(kb.Id, doc.Id, map[string]any{"counterparty": "Ромашка"})
	if n := len(a.app.OpenAI.EmbeddingInputs()); n != embedded {
		t.Errorf("released without re-embedding, got %d more inputs", n-embedded)
	}
}

func TestIndexJob_MetadataChangedMidIndexingEndsInThePayload(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	release := a.app.OpenAI.HoldEmbeddings()
	doc := a.addTextWith(kb.Id, "Договор", "Поставка угля", map[string]any{"counterparty": "Ромашка"})
	a.waitStatus(doc.Id, "indexing")
	a.patchMetadata(doc.Id, map[string]any{"counterparty": "Лютик"}) // its sync runs before the vectors exist
	release()
	a.waitStatus(doc.Id, "ready")
	a.waitPayload(kb.Id, doc.Id, map[string]any{"counterparty": "Лютик"})
}

func TestIndexJob_AFailureMidIndexingWithARequiredFieldAddedNeverLeavesChunksWithoutVectors(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Договоры", a.embeddingModel(map[string]any{})))
	release := a.app.OpenAI.HoldEmbeddings()
	doc := a.addText(kb.Id, "Договор", "Поставка угля")
	a.waitStatus(doc.Id, "indexing")
	a.addField(kb.Id, map[string]any{"key": "counterparty", "label": "Контрагент", "type": "text", "required": true})
	// Fault injection: the collection vanishes, so storing the vectors fails after the Chunks.
	if status, b := a.qdrant("DELETE", "/collections/kb_"+kb.Id.String()+"_v1", nil); status != http.StatusOK {
		t.Fatalf("dropping the collection: %d %s", status, b)
	}
	release()
	got := a.waitStatus(doc.Id, "failed")
	if got.ChunkCount != 0 {
		t.Errorf("a failed Document keeps no Chunks: %+v", got)
	}
	if got := a.patchMetadata(doc.Id, map[string]any{"counterparty": "Ромашка"}); got.Status != "failed" {
		t.Errorf("filling a value does not make a failed Document ready: %s", got.Status)
	}
}

func TestUpload_AMetadataPartAfterTheFileIsRefusedAndNothingIsStored(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	w, _ := mw.CreateFormFile("file", "contract.txt")
	w.Write([]byte("Договор поставки"))
	mw.WriteField("metadata", `{"counterparty": "Ромашка"}`)
	mw.Close()
	res, err := a.c.Post(a.app.URL+"/api/knowledge-bases/"+kb.Id.String()+"/documents/upload", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.ReadFrom(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusUnprocessableEntity || fieldCodes(t, b.Bytes())["metadata"] != "invalid_format" {
		t.Errorf("want 422 metadata invalid_format, got %d %s", res.StatusCode, b.Bytes())
	}
	if n := len(testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents", nil)).Items); n != 0 {
		t.Errorf("nothing is stored: %d Documents", n)
	}
}
