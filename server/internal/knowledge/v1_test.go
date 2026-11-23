package knowledge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// integrator calls the public /v1 API with one API Key.
type integrator struct {
	t      *testing.T
	app    *testkit.App
	secret string
}

// apiKey creates a key scoped to the Knowledge Base through the Admin API and returns an
// integrator holding its secret.
func (c client) apiKey(kbID uuid.UUID) integrator {
	c.t.Helper()
	k := testkit.Decode[httpapi.CreatedApiKey](c.t, c.must(http.StatusCreated, "POST", "/api/knowledge-bases/"+kbID.String()+"/api-keys", map[string]any{"name": "CRM sync"}))
	return integrator{c.t, c.app, k.Secret}
}

// call sends body as JSON (nil sends none).
func (i integrator) call(method, path string, body any) (int, []byte) {
	i.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, i.app.URL+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return i.do(req)
}

func (i integrator) do(req *http.Request) (int, []byte) {
	i.t.Helper()
	if i.secret != "" {
		req.Header.Set("Authorization", "Bearer "+i.secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		i.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func (i integrator) must(want int, method, path string, body any) []byte {
	i.t.Helper()
	status, b := i.call(method, path, body)
	if status != want {
		i.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, status, b)
	}
	return b
}

// multipart sends parts in order (the last named file is the file, named fileName).
func (i integrator) multipart(method, path string, fileName string, data []byte, parts ...[2]string) (int, []byte) {
	i.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, p := range parts {
		mw.WriteField(p[0], p[1])
	}
	w, _ := mw.CreateFormFile("file", fileName)
	w.Write(data)
	mw.Close()
	req, _ := http.NewRequest(method, i.app.URL+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return i.do(req)
}

func docs(kbID uuid.UUID) string { return "/v1/knowledge-bases/" + kbID.String() + "/documents" }

func byExternalID(kbID uuid.UUID, id string) string {
	return "/v1/knowledge-bases/" + kbID.String() + "/documents-by-external-id/" + url.PathEscape(id)
}

func (i integrator) document(kbID, id uuid.UUID) httpapi.Document {
	i.t.Helper()
	return testkit.Decode[httpapi.Document](i.t, i.must(http.StatusOK, "GET", docs(kbID)+"/"+id.String(), nil))
}

func (i integrator) waitStatus(kbID, id uuid.UUID, status httpapi.DocumentStatus) httpapi.Document {
	i.t.Helper()
	var d httpapi.Document
	testkit.Eventually(i.t, "Document "+id.String()+" "+string(status), func() bool {
		d = i.document(kbID, id)
		return d.Status == status
	})
	return d
}

func (i integrator) put(kbID uuid.UUID, externalID string, body any) (int, httpapi.UpsertedDocument) {
	i.t.Helper()
	status, b := i.call("PUT", byExternalID(kbID, externalID), body)
	if status >= 300 {
		i.t.Fatalf("PUT %s: %d %s", externalID, status, b)
	}
	return status, testkit.Decode[httpapi.UpsertedDocument](i.t, b)
}

func (i integrator) chunkText(kbID, id uuid.UUID) string {
	i.t.Helper()
	var parts []string
	for _, c := range testkit.Decode[httpapi.ChunkPage](i.t, i.must(http.StatusOK, "GET", docs(kbID)+"/"+id.String()+"/chunks", nil)).Items {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func TestAPIKeys_AdminCreatesNamesListsAndRevokesThemAndTheSecretIsShownOnceAndStoredOnlyAsAHash(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Договоры", a.embeddingModel(map[string]any{})))
	path := "/api/knowledge-bases/" + kb.Id.String() + "/api-keys"

	b := a.must(http.StatusCreated, "POST", path, map[string]any{"name": "  CRM sync  "})
	created := testkit.Decode[httpapi.CreatedApiKey](t, b)
	k := created.ApiKey
	if !strings.HasPrefix(created.Secret, "kb_live_") || len(created.Secret) < 30 {
		t.Errorf("the secret should be kb_live_ and a long random part: %q", created.Secret)
	}
	if k.Name != "CRM sync" || k.Scope != "knowledge_base" || k.ScopeId != kb.Id || k.Mask != "kb_live_…"+created.Secret[len(created.Secret)-4:] {
		t.Errorf("created key: %+v", k)
	}
	other := testkit.Decode[httpapi.CreatedApiKey](t, a.must(http.StatusCreated, "POST", path, map[string]any{"name": "Backup"}))
	if other.Secret == created.Secret {
		t.Error("two keys share a secret")
	}

	listBody := a.must(http.StatusOK, "GET", path, nil)
	list := testkit.Decode[httpapi.ApiKeyList](t, listBody).Items
	if len(list) != 2 || list[0].Id != k.Id || list[0].Name != "CRM sync" || list[1].Name != "Backup" {
		t.Errorf("list: %+v", list)
	}
	if bytes.Contains(listBody, []byte(created.Secret)) {
		t.Error("the list shows a secret again")
	}
	// Only a hash is kept: no stored value holds the secret.
	conn, err := pgx.Connect(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var rows string
	if err := conn.QueryRow(context.Background(), "SELECT coalesce(string_agg(k::text, ','), '') FROM api_keys k").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rows, created.Secret) || strings.Contains(rows, created.Secret[8:]) {
		t.Error("the secret is stored in plaintext")
	}

	status, b := a.call("POST", path, map[string]any{"name": "   "})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["name"] == "" {
		t.Errorf("a blank name: want 422 on name, got %d %s", status, b)
	}
	if status, b := a.call("POST", "/api/knowledge-bases/"+uuid.NewString()+"/api-keys", map[string]any{"name": "x"}); status != http.StatusNotFound {
		t.Errorf("a key for no Knowledge Base: want 404, got %d %s", status, b)
	}
	member := client{t, a.app, a.app.NewMember(t, a.c, "m@example.com")}
	if status, _ := member.call("GET", path, nil); status != http.StatusForbidden {
		t.Errorf("a Member listing keys: want 403, got %d", status)
	}

	key := integrator{t, a.app, created.Secret}
	key.must(http.StatusOK, "GET", "/v1/knowledge-bases/"+kb.Id.String()+"/metadata-fields", nil)
	a.must(http.StatusNoContent, "DELETE", "/api/api-keys/"+k.Id.String(), nil)
	status, b = key.call("GET", "/v1/knowledge-bases/"+kb.Id.String()+"/metadata-fields", nil)
	if status != http.StatusUnauthorized || !strings.Contains(string(b), `"unauthenticated"`) {
		t.Errorf("a revoked key: want 401 unauthenticated, got %d %s", status, b)
	}
	// A revoked key stays listed, marked; revoking it again changes nothing.
	list = testkit.Decode[httpapi.ApiKeyList](t, a.must(http.StatusOK, "GET", path, nil)).Items
	if len(list) != 2 || list[0].Id != k.Id || list[0].RevokedAt == nil || list[1].RevokedAt != nil {
		t.Fatalf("after revoking: %+v", list)
	}
	a.must(http.StatusNoContent, "DELETE", "/api/api-keys/"+k.Id.String(), nil)
	if again := testkit.Decode[httpapi.ApiKeyList](t, a.must(http.StatusOK, "GET", path, nil)).Items; !again[0].RevokedAt.Equal(*list[0].RevokedAt) {
		t.Errorf("revoking twice moved revoked_at: %v, then %v", list[0].RevokedAt, again[0].RevokedAt)
	}
	a.must(http.StatusNotFound, "DELETE", "/api/api-keys/"+uuid.NewString(), nil)
	// The scheme name is case-insensitive.
	req, _ := http.NewRequest("GET", a.app.URL+"/v1/knowledge-bases/"+kb.Id.String()+"/metadata-fields", nil)
	req.Header.Set("Authorization", "bearer "+other.Secret)
	if status, b := (integrator{t, a.app, ""}).do(req); status != http.StatusOK {
		t.Errorf("a lowercase bearer: want 200, got %d %s", status, b)
	}
}

func TestV1_AKeyWorksOnlyOnItsOwnKnowledgeBase(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{})
	kbA, kbB := a.createKB(kbBody("A", model)), a.createKB(kbBody("B", model))
	keyA, keyB := a.apiKey(kbA.Id), a.apiKey(kbB.Id)
	docB := testkit.Decode[httpapi.Document](t, keyB.must(http.StatusAccepted, "POST", docs(kbB.Id), map[string]any{"title": "b", "text": "Текст базы B."}))

	for _, path := range []string{
		"/v1/knowledge-bases/" + kbB.Id.String() + "/metadata-fields",
		docs(kbB.Id),
		docs(kbB.Id) + "/" + docB.Id.String(),
		docs(kbB.Id) + "/" + docB.Id.String() + "/chunks",
		"/v1/knowledge-bases/" + uuid.NewString() + "/metadata-fields",
	} {
		status, b := keyA.call("GET", path, nil)
		if status != http.StatusForbidden || !strings.Contains(string(b), `"forbidden"`) {
			t.Errorf("GET %s with the key of A: want 403 forbidden, got %d %s", path, status, b)
		}
	}
	if status, b := keyA.call("DELETE", docs(kbB.Id)+"/"+docB.Id.String(), nil); status != http.StatusForbidden {
		t.Errorf("deleting B's Document with A's key: want 403, got %d %s", status, b)
	}
	// B's Document through A's own path is not one of A's.
	if status, b := keyA.call("GET", docs(kbA.Id)+"/"+docB.Id.String(), nil); status != http.StatusNotFound {
		t.Errorf("B's Document under A: want 404, got %d %s", status, b)
	}
	for name, secret := range map[string]string{"no key": "", "an unknown key": "kb_live_NOTAKEY"} {
		if status, _ := (integrator{t, a.app, secret}).call("GET", docs(kbA.Id), nil); status != http.StatusUnauthorized {
			t.Errorf("%s: want 401, got %d", name, status)
		}
	}
	// A session does not open /v1.
	if status, _ := a.call("GET", docs(kbA.Id), nil); status != http.StatusUnauthorized {
		t.Errorf("an Admin session on /v1: want 401, got %d", status)
	}
	keyB.waitStatus(kbB.Id, docB.Id, "ready")
}

func TestV1_ReadsTheMetadataFieldSchema(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	fields := testkit.Decode[httpapi.MetadataFieldList](t, a.apiKey(kb.Id).must(http.StatusOK, "GET", "/v1/knowledge-bases/"+kb.Id.String()+"/metadata-fields", nil)).Items
	if len(fields) != len(contractFields) {
		t.Fatalf("want %d fields, got %+v", len(contractFields), fields)
	}
	if f := fields[0]; f.Key != "counterparty" || f.Label != "Контрагент" || f.Type != "text" || !f.Required {
		t.Errorf("first field: %+v", f)
	}
	if f := fields[2]; f.Key != "type" || f.Type != "select" || f.Required || len(f.Options) != 2 || f.Options[0].Key != "supply" || f.Options[0].Label != "Поставка" {
		t.Errorf("select field: %+v", f)
	}
}

func TestV1_CreatesFromJSONTextOrAMultipartFileWithMetadataAndExternalID(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	key := a.apiKey(kb.Id)

	b := key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{
		"title": "Договор 1", "text": "Поставка цемента в Москву.", "external_id": "crm-1",
		"metadata": map[string]any{"counterparty": "ООО Ромашка", "type": "supply"},
	})
	text := testkit.Decode[httpapi.Document](t, b)
	if text.Id == uuid.Nil || text.Status != "queued" || deref(text.ExternalId) != "crm-1" || text.Metadata["counterparty"] != "ООО Ромашка" {
		t.Errorf("text Document: %s", b)
	}

	status, b := key.multipart("POST", docs(kb.Id), "contract.txt", []byte("Услуги по уборке офиса."),
		[2]string{"metadata", `{"counterparty": "ИП Иванов", "regions": ["spb"]}`}, [2]string{"external_id", "crm-2"})
	if status != http.StatusAccepted {
		t.Fatalf("multipart: want 202, got %d %s", status, b)
	}
	file := testkit.Decode[httpapi.Document](t, b)
	if file.Status != "queued" || deref(file.FileName) != "contract.txt" || deref(file.ExternalId) != "crm-2" || file.Metadata["counterparty"] != "ИП Иванов" {
		t.Errorf("file Document: %s", b)
	}

	ready := key.waitStatus(kb.Id, file.Id, "ready")
	if ready.ChunkCount == 0 || ready.ContentHash == "" || ready.Error != nil {
		t.Errorf("ready Document: %+v", ready)
	}
	if got := key.chunkText(kb.Id, file.Id); !strings.Contains(got, "уборке") {
		t.Errorf("its Chunks: %q", got)
	}
	key.waitStatus(kb.Id, text.Id, "ready")
}

func TestV1_InvalidMetadataIs422ListingEveryErrorAndNoDocumentIsMade(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	key := a.apiKey(kb.Id)
	bad := map[string]any{"type": "lease", "amount": "many", "colour": "red", "signed_at": "2024-02-30"}
	want := map[string]string{
		"metadata.counterparty": "required", "metadata.type": "invalid_option", "metadata.amount": "invalid_type",
		"metadata.colour": "unknown_field", "metadata.signed_at": "invalid_date",
	}
	check := func(what string, status int, b []byte) {
		t.Helper()
		got := map[string]string{}
		if status == http.StatusUnprocessableEntity {
			got = fieldCodes(t, b)
		}
		for f, code := range want {
			if got[f] != code {
				t.Errorf("%s: want %s %s among the errors, got %d %s", what, f, code, status, b)
			}
		}
	}

	status, b := key.call("POST", docs(kb.Id), map[string]any{"title": "t", "text": "Текст.", "metadata": bad})
	check("JSON create", status, b)
	raw, _ := json.Marshal(bad)
	status, b = key.multipart("POST", docs(kb.Id), "a.txt", []byte("Текст файла."), [2]string{"metadata", string(raw)})
	check("multipart create", status, b)
	status, b = key.call("PUT", byExternalID(kb.Id, "crm-9"), map[string]any{"title": "t", "text": "Текст.", "metadata": bad})
	check("upsert", status, b)

	// Even alone, a missing required value is refused rather than made needs_metadata.
	status, b = key.call("POST", docs(kb.Id), map[string]any{"title": "t", "text": "Текст."})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["metadata.counterparty"] != "required" {
		t.Errorf("without the required value: want 422 required, got %d %s", status, b)
	}
	if page := testkit.Decode[httpapi.DocumentPage](t, key.must(http.StatusOK, "GET", docs(kb.Id), nil)); len(page.Items) != 0 {
		t.Errorf("refused requests made Documents: %+v", page.Items)
	}

	// A patch may not take a required value away either.
	d := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{
		"title": "t", "text": "Текст.", "metadata": map[string]any{"counterparty": "ООО Ромашка"},
	}))
	status, b = key.call("PATCH", docs(kb.Id)+"/"+d.Id.String(), map[string]any{"metadata": map[string]any{"counterparty": nil}})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["metadata.counterparty"] != "required" {
		t.Errorf("removing a required value: want 422 required, got %d %s", status, b)
	}
	if got := key.document(kb.Id, d.Id); got.Metadata["counterparty"] != "ООО Ромашка" {
		t.Errorf("the refused patch changed the Document: %+v", got.Metadata)
	}
}

func TestV1_ADuplicateWithoutExternalIDIs409WithTheExistingIDWhileTwoExternalIDsMayShareContent(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Вложения", a.embeddingModel(map[string]any{})))
	key := a.apiKey(kb.Id)
	body := map[string]any{"title": "Счёт", "text": "Счёт на оплату № 17."}

	first := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), body))
	status, b := key.call("POST", docs(kb.Id), body)
	if status != http.StatusConflict {
		t.Fatalf("a duplicate: want 409, got %d %s", status, b)
	}
	if e := testkit.Decode[httpapi.Error](t, b).Error; e.Code != "duplicate" || e.ExistingId == nil || *e.ExistingId != first.Id {
		t.Errorf("409 should name the existing Document: %s", b)
	}
	status, b = key.multipart("POST", docs(kb.Id), "invoice.txt", []byte("Счёт на оплату № 17."))
	if status != http.StatusConflict || !strings.Contains(string(b), first.Id.String()) {
		t.Errorf("the same content as a file: want 409 with the existing id, got %d %s", status, b)
	}

	// The same attachment on two CRM records: two Documents.
	one := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{"title": "Счёт", "text": "Счёт на оплату № 17.", "external_id": "deal-1"}))
	_, two := key.put(kb.Id, "deal-2", body)
	if one.Id == two.Id || one.Id == first.Id || two.Id == first.Id || one.ContentHash != two.ContentHash {
		t.Errorf("want three Documents with one content: %s %s %s", first.Id, one.Id, two.Id)
	}
	// An External ID is taken once.
	status, b = key.call("POST", docs(kb.Id), map[string]any{"title": "x", "text": "Другой текст.", "external_id": "deal-1"})
	if e := testkit.Decode[httpapi.Error](t, b).Error; status != http.StatusConflict || e.Code != "external_id_taken" || e.ExistingId == nil || *e.ExistingId != one.Id {
		t.Errorf("a taken External ID: want 409 external_id_taken naming it, got %d %s", status, b)
	}
}

func TestV1_UpsertByExternalIDCreatesReindexesOnNewContentAndOnlySyncsMetadataOtherwise(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	kb := a.contractsKB()
	key := a.apiKey(kb.Id)
	meta := map[string]any{"counterparty": "ООО Ромашка", "type": "supply"}

	status, d := key.put(kb.Id, "crm/42", map[string]any{"title": "Договор", "text": "Поставка цемента в Москву.", "metadata": meta})
	if status != http.StatusCreated || d.Unchanged || deref(d.ExternalId) != "crm/42" || d.Status != "queued" {
		t.Fatalf("first upsert: want 201, got %d %+v", status, d)
	}
	key.waitStatus(kb.Id, d.Id, "ready")
	a.waitPayload(kb.Id, d.Id, meta)
	embedded := len(a.app.OpenAI.EmbeddingInputs())

	status, again := key.put(kb.Id, "crm/42", map[string]any{"title": "Договор", "text": "Поставка цемента в Москву.", "metadata": meta})
	if status != http.StatusOK || !again.Unchanged || again.Id != d.Id || again.Status != "ready" {
		t.Errorf("the same version: want 200 unchanged, got %d %+v", status, again)
	}

	meta2 := map[string]any{"counterparty": "ООО Ромашка", "amount": 1500.0} // type dropped, amount added
	status, upd := key.put(kb.Id, "crm/42", map[string]any{"title": "Договор", "text": "Поставка цемента в Москву.", "metadata": meta2})
	if status != http.StatusOK || upd.Unchanged || upd.Status != "ready" || !jsonEqual(upd.Metadata, meta2) {
		t.Errorf("new Metadata only: want 200 with it, got %d %+v", status, upd)
	}
	a.waitPayload(kb.Id, d.Id, meta2)
	if n := len(a.app.OpenAI.EmbeddingInputs()); n != embedded {
		t.Errorf("a Metadata change re-embedded: %d embedding inputs, then %d", embedded, n)
	}

	status, re := key.put(kb.Id, "crm/42", map[string]any{"title": "Договор v2", "text": "Аренда склада в Казани.", "metadata": meta2})
	if status != http.StatusAccepted || re.Unchanged || re.Id != d.Id || re.Status != "queued" || re.Title != "Договор v2" || re.ContentHash == d.ContentHash {
		t.Errorf("new content: want 202 queued, got %d %+v", status, re)
	}
	key.waitStatus(kb.Id, d.Id, "ready")
	if got := key.chunkText(kb.Id, d.Id); !strings.Contains(got, "Казани") || strings.Contains(got, "цемента") {
		t.Errorf("the Chunks should be the new content's: %q", got)
	}
	if page := testkit.Decode[httpapi.DocumentPage](t, key.must(http.StatusOK, "GET", docs(kb.Id), nil)); len(page.Items) != 1 {
		t.Errorf("upserts made more than one Document: %d", len(page.Items))
	}

	// Files: the same bytes are unchanged, other bytes re-index.
	status, b := key.multipart("PUT", byExternalID(kb.Id, "crm-file"), "scan.txt", []byte("Первая версия файла."), [2]string{"metadata", `{"counterparty": "ИП Иванов"}`})
	file := testkit.Decode[httpapi.UpsertedDocument](t, b)
	if status != http.StatusCreated || deref(file.FileName) != "scan.txt" {
		t.Fatalf("file upsert: want 201, got %d %s", status, b)
	}
	key.waitStatus(kb.Id, file.Id, "ready")
	status, b = key.multipart("PUT", byExternalID(kb.Id, "crm-file"), "scan.txt", []byte("Первая версия файла."), [2]string{"metadata", `{"counterparty": "ИП Иванов"}`})
	if status != http.StatusOK || !testkit.Decode[httpapi.UpsertedDocument](t, b).Unchanged {
		t.Errorf("the same file: want 200 unchanged, got %d %s", status, b)
	}
	status, b = key.multipart("PUT", byExternalID(kb.Id, "crm-file"), "scan-v2.txt", []byte("Вторая версия файла."), [2]string{"metadata", `{"counterparty": "ИП Иванов"}`})
	if status != http.StatusAccepted || deref(testkit.Decode[httpapi.UpsertedDocument](t, b).FileName) != "scan-v2.txt" {
		t.Errorf("another file: want 202, got %d %s", status, b)
	}
	v2 := key.waitStatus(kb.Id, file.Id, "ready")
	if got := key.chunkText(kb.Id, file.Id); !strings.Contains(got, "Вторая") {
		t.Errorf("the file's Chunks should be the new version's: %q", got)
	}
	// Only the current version's file is kept, and the download serves it.
	entries, _ := os.ReadDir(filepath.Join(files, "kb", kb.Id.String(), "docs", file.Id.String()))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || !strings.HasPrefix(names[0], "original") || v2.ContentHash == file.ContentHash {
		t.Errorf("the Document's folder should hold the new version's file only: %v", names)
	}
	if res, body := a.download(file.Id, nil); res.StatusCode != http.StatusOK || string(body) != "Вторая версия файла." {
		t.Errorf("download after the replace: %d %q", res.StatusCode, body)
	}
	if incoming, _ := os.ReadDir(filepath.Join(files, "kb", kb.Id.String(), "incoming")); len(incoming) != 0 {
		t.Errorf("staged files were left behind: %v", incoming)
	}
}

func TestV1_ConcurrentFirstUpsertsOfOneExternalIDMakeOneDocument(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Гонки", a.embeddingModel(map[string]any{})))
	key := a.apiKey(kb.Id)
	const n = 8
	statuses := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			var b []byte
			if i%2 == 0 {
				statuses[i], b = key.call("PUT", byExternalID(kb.Id, "same"), map[string]any{"title": "t", "text": fmt.Sprintf("Версия %d.", i)})
			} else {
				statuses[i], b = key.multipart("PUT", byExternalID(kb.Id, "same"), "f.txt", []byte(fmt.Sprintf("Файл %d.", i)))
			}
			if statuses[i] >= 300 {
				t.Errorf("PUT %d: %d %s", i, statuses[i], b)
			}
		})
	}
	wg.Wait()
	if created := slices.Index(statuses, http.StatusCreated); created < 0 || slices.Index(statuses[created+1:], http.StatusCreated) >= 0 {
		t.Errorf("want exactly one 201, got %v", statuses)
	}
	page := testkit.Decode[httpapi.DocumentPage](t, key.must(http.StatusOK, "GET", docs(kb.Id), nil))
	if len(page.Items) != 1 {
		t.Fatalf("want one Document, got %d", len(page.Items))
	}
	key.waitStatus(kb.Id, page.Items[0].Id, "ready")
}

func TestV1_ALongURLEncodedExternalIDIsCheckedDecoded(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Длинные", a.embeddingModel(map[string]any{})))
	key := a.apiKey(kb.Id)
	id := "crm/" + strings.Repeat("Ж", 250) + "%" // 255 characters, 760 bytes percent-encoded

	d := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{"title": "t", "text": "Текст.", "external_id": id}))
	status, u := key.put(kb.Id, id, map[string]any{"title": "t", "text": "Текст."})
	if status != http.StatusOK || !u.Unchanged || u.Id != d.Id || deref(u.ExternalId) != id {
		t.Errorf("upsert of the same External ID: want 200 unchanged, got %d %+v", status, u)
	}
	status, b := key.call("PUT", byExternalID(kb.Id, id+"Ж"), map[string]any{"title": "t", "text": "Текст."})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["external_id"] != "too_long" {
		t.Errorf("256 characters: want 422 external_id too_long, got %d %s", status, b)
	}
	key.must(http.StatusNoContent, "DELETE", byExternalID(kb.Id, id), nil)
	key.must(http.StatusNotFound, "GET", docs(kb.Id)+"/"+d.Id.String(), nil)
}

func TestV1_ANewerVersionWinsOverOneStillIndexing(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Версии", a.embeddingModel(map[string]any{})))
	key := a.apiKey(kb.Id)
	release := a.app.OpenAI.HoldEmbeddingsOf("первая")
	defer release()

	_, d := key.put(kb.Id, "doc-1", map[string]any{"title": "v1", "text": "Это первая версия."})
	key.waitStatus(kb.Id, d.Id, "indexing")
	status, d2 := key.put(kb.Id, "doc-1", map[string]any{"title": "v2", "text": "Это вторая версия."})
	if status != http.StatusAccepted {
		t.Fatalf("a newer version: want 202, got %d", status)
	}
	key.waitStatus(kb.Id, d2.Id, "ready")
	// The first version's job was cancelled, not left waiting on its embeddings.
	conn, err := pgx.Connect(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	testkit.Eventually(t, "the first version's index job is cancelled", func() bool {
		var n int
		err := conn.QueryRow(context.Background(), `SELECT count(*) FROM river_job WHERE kind = 'index_document' AND args->>'document_id' = $1 AND state = 'cancelled'`, d.Id.String()).Scan(&n)
		return err == nil && n == 1
	})
	release()
	got := key.waitStatus(kb.Id, d.Id, "ready")
	if text := key.chunkText(kb.Id, d.Id); got.Title != "v2" || !strings.Contains(text, "вторая") || strings.Contains(text, "первая") {
		t.Errorf("want the second version indexed, got %q: %q", got.Title, text)
	}
	if n := a.pointCount(kb.Id, d.Id); n != got.ChunkCount {
		t.Errorf("want one vector per Chunk (%d), got %d", got.ChunkCount, n)
	}
}

func TestV1_PatchesReplacesGetsListsReadsChunksAndDeletesByIDOrExternalID(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.contractsKB()
	key := a.apiKey(kb.Id)
	path := func(id uuid.UUID) string { return docs(kb.Id) + "/" + id.String() }

	d := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{
		"title": "Договор", "text": "Поставка цемента в Москву.", "external_id": "crm-1",
		"metadata": map[string]any{"counterparty": "ООО Ромашка", "type": "supply", "amount": 10.0},
	}))
	other := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{
		"title": "Услуги", "text": "Уборка офиса.", "metadata": map[string]any{"counterparty": "ИП Иванов", "type": "services"},
	}))
	got := key.waitStatus(kb.Id, d.Id, "ready")
	if got.ChunkCount == 0 || got.Error != nil || len(got.ContentHash) != 64 {
		t.Errorf("get: %+v", got)
	}
	key.waitStatus(kb.Id, other.Id, "ready")

	// Merge patch: null removes, other keys stay; enabled toggles.
	p := testkit.Decode[httpapi.Document](t, key.must(http.StatusOK, "PATCH", path(d.Id), map[string]any{"metadata": map[string]any{"amount": nil, "signed": true}, "enabled": false}))
	if !jsonEqual(p.Metadata, map[string]any{"counterparty": "ООО Ромашка", "type": "supply", "signed": true}) || p.Enabled || p.Status != "disabled" {
		t.Errorf("patched: %+v", p)
	}
	key.must(http.StatusOK, "PATCH", path(d.Id), map[string]any{"enabled": true})

	// List with filters on status, Metadata and System Fields, and a cursor.
	list := func(query string) []uuid.UUID {
		t.Helper()
		var ids []uuid.UUID
		for _, x := range testkit.Decode[httpapi.DocumentPage](t, key.must(http.StatusOK, "GET", docs(kb.Id)+query, nil)).Items {
			ids = append(ids, x.Id)
		}
		return ids
	}
	for query, want := range map[string][]uuid.UUID{
		"?filter=type:eq:services":            {other.Id},
		"?filter=external_id:eq:crm-1":        {d.Id},
		"?status=ready&filter=signed:eq:true": {d.Id},
		"?filter=title:contains:услуг":        {other.Id},
	} {
		if got := list(query); len(got) != len(want) || got[0] != want[0] {
			t.Errorf("list %s: want %v, got %v", query, want, got)
		}
	}
	page := testkit.Decode[httpapi.DocumentPage](t, key.must(http.StatusOK, "GET", docs(kb.Id)+"?limit=1", nil))
	if len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatalf("first page: %+v", page)
	}
	if rest := list("?cursor=" + page.NextCursor.String()); len(rest) != 1 || rest[0] == page.Items[0].Id {
		t.Errorf("second page: %v", rest)
	}

	// Replace the content: new text re-indexes, the same is unchanged, the Metadata stays.
	b := key.must(http.StatusAccepted, "PUT", path(d.Id)+"/content", map[string]any{"text": "Аренда склада в Казани."})
	if r := testkit.Decode[httpapi.UpsertedDocument](t, b); r.Title != "Договор" || r.Unchanged || r.Metadata["counterparty"] != "ООО Ромашка" {
		t.Errorf("replaced: %s", b)
	}
	key.waitStatus(kb.Id, d.Id, "ready")
	if text := key.chunkText(kb.Id, d.Id); !strings.Contains(text, "Казани") || strings.Contains(text, "цемента") {
		t.Errorf("Chunks after the replace: %q", text)
	}
	if r := testkit.Decode[httpapi.UpsertedDocument](t, key.must(http.StatusOK, "PUT", path(d.Id)+"/content", map[string]any{"text": "Аренда склада в Казани."})); !r.Unchanged {
		t.Errorf("the same content again: want unchanged, got %+v", r)
	}
	// Without an External ID, content another such Document has is a duplicate.
	third := testkit.Decode[httpapi.Document](t, key.must(http.StatusAccepted, "POST", docs(kb.Id), map[string]any{
		"title": "Третий", "text": "Третий текст.", "metadata": map[string]any{"counterparty": "АО Лес"},
	}))
	status, b := key.call("PUT", path(other.Id)+"/content", map[string]any{"text": "Третий текст."})
	if status != http.StatusConflict || !strings.Contains(string(b), third.Id.String()) {
		t.Errorf("another Document's content: want 409 naming it, got %d %s", status, b)
	}
	if got := key.document(kb.Id, other.Id); got.ContentHash != other.ContentHash || got.Status != "ready" {
		t.Errorf("the refused replace changed the Document: %+v", got)
	}

	// Delete by id and by External ID.
	key.must(http.StatusNoContent, "DELETE", path(other.Id), nil)
	key.must(http.StatusNotFound, "GET", path(other.Id), nil)
	key.must(http.StatusNoContent, "DELETE", byExternalID(kb.Id, "crm-1"), nil)
	key.must(http.StatusNotFound, "GET", path(d.Id), nil)
	key.must(http.StatusNotFound, "DELETE", byExternalID(kb.Id, "crm-1"), nil)
	testkit.Eventually(t, "the deleted Documents' vectors are gone", func() bool {
		return a.pointCount(kb.Id, d.Id) == 0 && a.pointCount(kb.Id, other.Id) == 0
	})
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func TestV1_AFileOverTheUploadLimitIs413AndMakesNoDocument(t *testing.T) {
	t.Parallel()
	a := newAdmin(t, "MAX_UPLOAD_BYTES=1024")
	kb := a.createKB(kbBody("Лимит", a.embeddingModel(map[string]any{})))
	key := a.apiKey(kb.Id)
	big := bytes.Repeat([]byte("а"), 1024)
	for name, send := range map[string]func() (int, []byte){
		"create": func() (int, []byte) { return key.multipart("POST", docs(kb.Id), "big.txt", big) },
		"upsert": func() (int, []byte) { return key.multipart("PUT", byExternalID(kb.Id, "big"), "big.txt", big) },
	} {
		status, b := send()
		if status != http.StatusRequestEntityTooLarge || !strings.Contains(string(b), `"payload_too_large"`) {
			t.Errorf("%s over the limit: want 413 payload_too_large, got %d %s", name, status, b)
		}
	}
	if page := testkit.Decode[httpapi.DocumentPage](t, key.must(http.StatusOK, "GET", docs(kb.Id), nil)); len(page.Items) != 0 {
		t.Errorf("refused uploads made Documents: %+v", page.Items)
	}
}

func TestV1_AnUpsertRacingADeleteOfItsExternalIDCreatesItAgain(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Удаления", a.embeddingModel(map[string]any{})))
	key := a.apiKey(kb.Id)
	for i := range 10 {
		key.put(kb.Id, "rec", map[string]any{"title": "t", "text": fmt.Sprintf("Версия %d.", i)})
		var put, del int
		var b []byte
		var wg sync.WaitGroup
		wg.Go(func() {
			put, b = key.call("PUT", byExternalID(kb.Id, "rec"), map[string]any{"title": "t", "text": fmt.Sprintf("Новая %d.", i)})
		})
		wg.Go(func() { del, _ = key.call("DELETE", byExternalID(kb.Id, "rec"), nil) })
		wg.Wait()
		if put >= 300 || del != http.StatusNoContent && del != http.StatusNotFound {
			t.Fatalf("round %d: PUT %d %s, DELETE %d", i, put, b, del)
		}
	}
}

func TestV1_ReplacingATextStillIndexingWithAudioTranscribesAndIndexesTheAudio(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(0)
	key := a.apiKey(kb.Id)
	a.app.OpenAI.SetTranscript("Расшифровка записи о штрафах.")
	release := a.app.OpenAI.HoldEmbeddingsOf("первая")
	defer release()

	_, d := key.put(kb.Id, "rec", map[string]any{"title": "v1", "text": "Это первая версия."})
	key.waitStatus(kb.Id, d.Id, "indexing")
	status, b := key.multipart("PUT", byExternalID(kb.Id, "rec"), "call.mp3", []byte("audio bytes"))
	if status != http.StatusAccepted {
		t.Fatalf("audio version: want 202, got %d %s", status, b)
	}
	release()
	got := key.waitStatus(kb.Id, d.Id, "ready")
	if text := key.chunkText(kb.Id, d.Id); deref(got.FileName) != "call.mp3" || !strings.Contains(text, "Расшифровка") {
		t.Errorf("want the audio's Transcript indexed, got %+v: %q", got, text)
	}
}
