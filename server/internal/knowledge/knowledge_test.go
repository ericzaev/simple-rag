package knowledge_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
	"rag-assistant/server/internal/testkit"
	"rag-assistant/server/internal/vector"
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

func (c client) call(method, path string, body any) (int, []byte) {
	c.t.Helper()
	res, b := c.app.Call(c.t, c.c, method, path, body)
	return res.StatusCode, b
}

func (c client) must(want int, method, path string, body any) []byte {
	c.t.Helper()
	status, b := c.call(method, path, body)
	if status != want {
		c.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, status, b)
	}
	return b
}

// embeddingModel registers the fake server's embedding Model and returns its id.
func (c client) embeddingModel(body map[string]any) uuid.UUID {
	c.t.Helper()
	p := testkit.Decode[httpapi.Provider](c.t, c.must(http.StatusCreated, "POST", "/api/providers", map[string]any{"name": "Fake", "base_url": c.app.OpenAI.URL}))
	body["name"], body["type"] = "fake-embedding", "embedding"
	return testkit.Decode[httpapi.Model](c.t, c.must(http.StatusCreated, "POST", "/api/providers/"+p.Id.String()+"/models", body)).Id
}

func kbBody(name string, modelID uuid.UUID) map[string]any {
	return map[string]any{
		"name": name, "embedding_model_id": modelID, "chunk_size": 40, "chunk_overlap": 0,
		"separator": "paragraph", "score_threshold": 0.4,
	}
}

func (c client) createKB(body map[string]any) httpapi.KnowledgeBase {
	c.t.Helper()
	return testkit.Decode[httpapi.KnowledgeBase](c.t, c.must(http.StatusCreated, "POST", "/api/knowledge-bases", body))
}

func (c client) addText(kbID uuid.UUID, title, text string) httpapi.Document {
	c.t.Helper()
	return testkit.Decode[httpapi.Document](c.t, c.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+kbID.String()+"/documents", map[string]any{"title": title, "text": text}))
}

func (c client) document(id uuid.UUID) httpapi.Document {
	c.t.Helper()
	return testkit.Decode[httpapi.Document](c.t, c.must(http.StatusOK, "GET", "/api/documents/"+id.String(), nil))
}

func (c client) waitStatus(id uuid.UUID, status httpapi.DocumentStatus) httpapi.Document {
	c.t.Helper()
	var d httpapi.Document
	testkit.Eventually(c.t, fmt.Sprintf("Document %s %s", id, status), func() bool {
		d = c.document(id)
		return d.Status == status
	})
	return d
}

func (c client) chunks(docID uuid.UUID) []httpapi.Chunk {
	c.t.Helper()
	return testkit.Decode[httpapi.ChunkPage](c.t, c.must(http.StatusOK, "GET", "/api/documents/"+docID.String()+"/chunks", nil)).Items
}

// qdrant calls Qdrant's REST API directly, to check what the server left there.
func (c client) qdrant(method, path string, body any) (int, []byte) {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.app.QdrantURL+path, r)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

// pointCount counts the Document's vectors in the Knowledge Base's collection, through its alias.
func (c client) pointCount(kbID, docID uuid.UUID) int {
	c.t.Helper()
	status, b := c.qdrant("POST", "/collections/kb_"+kbID.String()+"/points/count", map[string]any{
		"exact": true, "filter": map[string]any{"must": []any{map[string]any{"key": "document_id", "match": map[string]any{"value": docID}}}},
	})
	if status != http.StatusOK {
		c.t.Fatalf("counting points: %d %s", status, b)
	}
	return testkit.Decode[struct{ Result struct{ Count int } }](c.t, b).Result.Count
}

func (c client) aliasTarget(kbID uuid.UUID) string {
	c.t.Helper()
	_, b := c.qdrant("GET", "/aliases", nil)
	type alias struct {
		AliasName      string `json:"alias_name"`
		CollectionName string `json:"collection_name"`
	}
	for _, a := range testkit.Decode[struct{ Result struct{ Aliases []alias } }](c.t, b).Result.Aliases {
		if a.AliasName == "kb_"+kbID.String() {
			return a.CollectionName
		}
	}
	return ""
}

func fieldCodes(t *testing.T, body []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, e := range testkit.Decode[httpapi.ValidationErrors](t, body).Errors {
		out[e.Field] = e.Code
	}
	return out
}

func TestKnowledgeBase_AdminCreatesOneWithItsSettingsAndItsOwnCollectionBehindAnAlias(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{})

	body := kbBody("  Договоры  ", model)
	body["description"], body["chunk_size"], body["chunk_overlap"], body["separator"] = "Contracts", 200, 20, "sentence"
	kb := a.createKB(body)
	if kb.Name != "Договоры" || kb.Description != "Contracts" || kb.EmbeddingModelId != model || kb.ChunkSize != 200 || kb.ChunkOverlap != 20 ||
		kb.Separator != "sentence" || kb.ScoreThreshold != 0.4 || kb.VectorSize != testkit.EmbeddingDim || len(kb.Warnings) != 0 || kb.DocumentCount != 0 {
		t.Errorf("created Knowledge Base does not match its settings: %+v", kb)
	}
	if got := testkit.Decode[httpapi.KnowledgeBase](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String(), nil)); got.Name != kb.Name {
		t.Errorf("get: %+v", got)
	}
	if list := testkit.Decode[httpapi.KnowledgeBaseList](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases", nil)).Items; len(list) != 1 || list[0].Id != kb.Id {
		t.Errorf("list: %+v", list)
	}

	collection := "kb_" + kb.Id.String() + "_v1"
	if got := a.aliasTarget(kb.Id); got != collection {
		t.Errorf("alias kb_<id> should point at %s, got %q", collection, got)
	}
	status, b := a.qdrant("GET", "/collections/"+collection, nil)
	var info struct {
		Result struct {
			Config struct {
				Params struct {
					Vectors struct{ Size int } `json:"vectors"`
				} `json:"params"`
			} `json:"config"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &info); status != http.StatusOK || info.Result.Config.Params.Vectors.Size != testkit.EmbeddingDim {
		t.Errorf("collection should hold %d-dimension vectors: %d %s", testkit.EmbeddingDim, status, b)
	}

	status, b = a.call("POST", "/api/knowledge-bases", kbBody("Договоры", model))
	if e := testkit.Decode[httpapi.Error](t, b); status != http.StatusConflict || e.Error.Code != "name_taken" || e.Error.ExistingId == nil || *e.Error.ExistingId != kb.Id {
		t.Errorf("duplicate name: want 409 name_taken with existing_id, got %d %s", status, b)
	}

	upd := kbBody("Contracts", model)
	delete(upd, "embedding_model_id")
	upd["chunk_size"], upd["separator"], upd["score_threshold"] = 64, "line", 0.25
	got := testkit.Decode[httpapi.KnowledgeBase](t, a.must(http.StatusOK, "PUT", "/api/knowledge-bases/"+kb.Id.String(), upd))
	if got.Name != "Contracts" || got.ChunkSize != 64 || got.Separator != "line" || got.ScoreThreshold != 0.25 || got.Description != "" || got.VectorSize != kb.VectorSize {
		t.Errorf("update: %+v", got)
	}
	upd["embedding_model_id"] = model
	if status, b := a.call("PUT", "/api/knowledge-bases/"+kb.Id.String(), upd); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["embedding_model_id"] != "unknown_field" {
		t.Errorf("changing the embedding Model is not possible here: want 422 unknown_field, got %d %s", status, b)
	}
}

func TestKnowledgeBase_InvalidSettingsAreRefusedAllAtOnce(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{})
	p := testkit.Decode[httpapi.ProviderList](t, a.must(http.StatusOK, "GET", "/api/providers", nil)).Items[0]
	chat := testkit.Decode[httpapi.Model](t, a.must(http.StatusCreated, "POST", "/api/providers/"+p.Id.String()+"/models", map[string]any{"name": "fake-chat", "type": "chat"}))

	body := kbBody("   ", chat.Id)
	body["chunk_overlap"] = 40
	status, b := a.call("POST", "/api/knowledge-bases", body)
	if want := map[string]string{"name": "required", "chunk_overlap": "out_of_range", "embedding_model_id": "not_applicable"}; status != http.StatusUnprocessableEntity || !maps.Equal(fieldCodes(t, b), want) {
		t.Errorf("want 422 %v, got %d %s", want, status, b)
	}
	if status, b := a.call("POST", "/api/knowledge-bases", kbBody("KB", uuid.New())); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["embedding_model_id"] != "invalid_option" {
		t.Errorf("unknown Model: want 422 invalid_option, got %d %s", status, b)
	}
	body = kbBody("KB", model)
	body["separator"], body["score_threshold"], body["chunk_size"] = "word", 1.5, 0
	if want := map[string]string{"separator": "invalid_option", "score_threshold": "out_of_range", "chunk_size": "out_of_range"}; !maps.Equal(fieldCodes(t, a.must(http.StatusUnprocessableEntity, "POST", "/api/knowledge-bases", body)), want) {
		t.Errorf("want %v", want)
	}
	if list := testkit.Decode[httpapi.KnowledgeBaseList](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases", nil)).Items; len(list) != 0 {
		t.Errorf("nothing should have been created: %+v", list)
	}
}

func TestKnowledgeBase_WarnsWhenChunkSizeExceedsTheModelsMaxInputTokens(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{"max_input_tokens": 256})

	body := kbBody("Big chunks", model)
	body["chunk_size"] = 512
	kb := a.createKB(body)
	if len(kb.Warnings) != 1 || kb.Warnings[0].Code != "chunk_exceeds_model_limit" || kb.Warnings[0].Field != "chunk_size" || !strings.Contains(kb.Warnings[0].Message, "256") {
		t.Errorf("want one chunk_exceeds_model_limit warning naming 256, got %+v", kb.Warnings)
	}
	delete(body, "embedding_model_id")
	body["chunk_size"] = 256
	if got := testkit.Decode[httpapi.KnowledgeBase](t, a.must(http.StatusOK, "PUT", "/api/knowledge-bases/"+kb.Id.String(), body)); len(got.Warnings) != 0 {
		t.Errorf("a chunk size within the limit has no warning: %+v", got.Warnings)
	}
}

func TestKnowledgeBase_WhenTheProbeEmbeddingFailsCreateIsAnUpstreamErrorAndLeavesNothing(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{})
	a.app.OpenAI.RequireAPIKey("sk-the-right-key")

	status, b := a.call("POST", "/api/knowledge-bases", kbBody("KB", model))
	if e := testkit.Decode[httpapi.Error](t, b); status != http.StatusBadGateway || e.Error.Code != "upstream_error" || !strings.Contains(e.Error.Message, "401") {
		t.Errorf("want 502 upstream_error with the provider's 401, got %d %s", status, b)
	}
	if list := testkit.Decode[httpapi.KnowledgeBaseList](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases", nil)).Items; len(list) != 0 {
		t.Errorf("nothing should have been created: %+v", list)
	}
}

const signs = "Знак 1.1 Железнодорожный переезд со шлагбаумом.\n\nЗнак 1.2 Железнодорожный переезд без шлагбаума.\n\nЗнак 1.3 Однопутная железная дорога."

// normHash is the contract for Chunk.text_hash: sha256 of the lower-cased text with whitespace collapsed.
func normHash(s string) string {
	h := sha256.Sum256([]byte(strings.Join(strings.Fields(strings.ToLower(s)), " ")))
	return hex.EncodeToString(h[:])
}

// estTokens is the contract for Chunk.token_count: ¼ token per ASCII character, ¾ per
// 2-byte one (Cyrillic), 1½ per wider one, rounded up.
func estTokens(s string) int {
	q := 0
	for _, r := range s {
		q += map[int]int{1: 1, 2: 3, 3: 6, 4: 6}[utf8.RuneLen(r)]
	}
	return (q + 3) / 4
}

func TestTextDocument_GoesQueuedIndexingReadyAndItsChunksAreVisible(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{}))) // 40 tokens: one sign per Chunk

	release := a.app.OpenAI.HoldEmbeddings()
	doc := a.addText(kb.Id, "  Дорожные знаки ", signs)
	if doc.Status != "queued" || doc.Title != "Дорожные знаки" || doc.KnowledgeBaseId != kb.Id || doc.Error != nil || doc.ChunkCount != 0 {
		t.Errorf("a new Document is queued: %+v", doc)
	}
	if sum := sha256.Sum256([]byte(signs)); doc.ContentHash != hex.EncodeToString(sum[:]) {
		t.Errorf("content_hash is the sha256 of the text, got %s", doc.ContentHash)
	}
	a.waitStatus(doc.Id, "indexing")
	release()
	doc = a.waitStatus(doc.Id, "ready")

	want := strings.Split(signs, "\n\n")
	cs := a.chunks(doc.Id)
	if doc.ChunkCount != len(want) || len(cs) != len(want) {
		t.Fatalf("want %d Chunks, one per sign; got count %d and %+v", len(want), doc.ChunkCount, cs)
	}
	for i, c := range cs {
		if c.Position != i || c.Text != want[i] || c.TokenCount != estTokens(want[i]) || c.TextHash != normHash(want[i]) {
			t.Errorf("Chunk %d: %+v", i, c)
		}
	}
	if n := a.pointCount(kb.Id, doc.Id); n != len(want) {
		t.Errorf("want one vector per Chunk, got %d", n)
	}

	page := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents", nil))
	if len(page.Items) != 1 || page.Items[0].Status != "ready" || page.Items[0].ChunkCount != 3 || page.NextCursor != nil {
		t.Errorf("list: %+v", page)
	}
	if got := testkit.Decode[httpapi.KnowledgeBase](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String(), nil)); got.DocumentCount != 1 {
		t.Errorf("document_count: %d", got.DocumentCount)
	}

	if want := map[string]string{"title": "required", "text": "required"}; !maps.Equal(fieldCodes(t, a.must(http.StatusUnprocessableEntity, "POST", "/api/knowledge-bases/"+kb.Id.String()+"/documents", map[string]any{"title": " ", "text": "\n "})), want) {
		t.Errorf("blank title and text: want %v", want)
	}
	if status, _ := a.call("POST", "/api/knowledge-bases/"+uuid.NewString()+"/documents", map[string]any{"title": "x", "text": "y"}); status != http.StatusNotFound {
		t.Errorf("unknown Knowledge Base: want 404, got %d", status)
	}
}

func TestDocuments_ListPagesWithACursorAndFiltersByStatus(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{})
	kb := a.createKB(kbBody("Notes", model))
	var ids []uuid.UUID
	for i := range 3 {
		ids = append(ids, a.addText(kb.Id, fmt.Sprintf("Note %d", i), fmt.Sprintf("note number %d", i)).Id)
	}
	for _, id := range ids {
		a.waitStatus(id, "ready")
	}
	base := "/api/knowledge-bases/" + kb.Id.String() + "/documents"
	p1 := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", base+"?limit=2", nil))
	if len(p1.Items) != 2 || p1.Items[0].Id != ids[0] || p1.NextCursor == nil || *p1.NextCursor != ids[1] {
		t.Fatalf("first page: %+v", p1)
	}
	p2 := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", base+"?limit=2&cursor="+p1.NextCursor.String(), nil))
	if len(p2.Items) != 1 || p2.Items[0].Id != ids[2] || p2.NextCursor != nil {
		t.Errorf("last page: %+v", p2)
	}
	if got := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", base+"?status=failed", nil)); len(got.Items) != 0 {
		t.Errorf("no Document failed: %+v", got)
	}
	if status, b := a.call("GET", base+"?status=done", nil); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["status"] != "invalid_option" {
		t.Errorf("unknown status: want 422, got %d %s", status, b)
	}
}

func TestTextDocument_FailsWithAReasonWhenTheEmbeddingModelRefuses(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("KB", a.embeddingModel(map[string]any{})))
	a.app.OpenAI.RequireAPIKey("sk-key-the-provider-lacks")

	doc := a.waitStatus(a.addText(kb.Id, "Doc", "some text").Id, "failed")
	if doc.Error == nil || !strings.Contains(*doc.Error, "fake-embedding") || !strings.Contains(*doc.Error, "401") {
		t.Errorf("want a reason naming the Model and the provider's 401, got %v", doc.Error)
	}
	failed := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents?status=failed", nil))
	if len(failed.Items) != 1 || failed.Items[0].Id != doc.Id {
		t.Errorf("status filter: %+v", failed)
	}
}

// reindex enqueues the Document's index job again, as a retry or a re-index would, and
// waits for it to complete.
func reindex(t *testing.T, app *testkit.App, docID uuid.UUID) {
	t.Helper()
	enqueueIndex(t, app, docID, "completed")
}

// enqueueIndex enqueues the Document's index job and waits for the job to reach state.
func enqueueIndex(t *testing.T, app *testkit.App, docID uuid.UUID, state string) {
	t.Helper()
	enqueueJob(t, app, knowledge.IndexDocumentArgs{DocumentID: docID}, state)
}

// enqueueJob enqueues a job and waits for it to reach state.
func enqueueJob(t *testing.T, app *testkit.App, args river.JobArgs, state string) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := q.Insert(ctx, args, nil)
	if err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "the "+args.Kind()+" job is "+state, func() bool {
		var got string
		if err := pool.QueryRow(ctx, `SELECT state FROM river_job WHERE id = $1`, res.Job.ID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got == state
	})
}

func TestIndexJob_RerunningItLeavesNoDuplicateOrStaleVectors(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")
	before := a.chunks(doc.Id)

	reindex(t, a.app, doc.Id)
	after := a.chunks(doc.Id)
	if len(after) != len(before) {
		t.Fatalf("re-run changed the Chunks: %+v -> %+v", before, after)
	}
	for i := range after {
		if after[i].Id != before[i].Id {
			t.Errorf("Chunk %d changed id on re-run: %s -> %s", i, before[i].Id, after[i].Id)
		}
	}
	if n := a.pointCount(kb.Id, doc.Id); n != len(before) {
		t.Errorf("want %d vectors after a re-run, got %d", len(before), n)
	}

	// Fault injection: the text shrinks under the job, so one Chunk goes away.
	pool, err := pgxpool.New(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	shorter := strings.Join(strings.Split(signs, "\n\n")[:2], "\n\n")
	if _, err := pool.Exec(context.Background(), `UPDATE documents SET text = $2 WHERE id = $1`, doc.Id, shorter); err != nil {
		t.Fatal(err)
	}
	reindex(t, a.app, doc.Id)
	if cs := a.chunks(doc.Id); len(cs) != 2 || a.document(doc.Id).ChunkCount != 2 {
		t.Errorf("want 2 Chunks after the text shrank, got %+v", cs)
	}
	if n := a.pointCount(kb.Id, doc.Id); n != 2 {
		t.Errorf("want the stale vector gone, got %d vectors", n)
	}
}

func TestDeletingAKnowledgeBase_RemovesItsDocumentsChunksCollectionAndAlias(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Doomed", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")

	a.must(http.StatusNoContent, "DELETE", "/api/knowledge-bases/"+kb.Id.String(), nil)
	for _, path := range []string{"/api/knowledge-bases/" + kb.Id.String(), "/api/documents/" + doc.Id.String(), "/api/documents/" + doc.Id.String() + "/chunks", "/api/knowledge-bases/" + kb.Id.String() + "/documents"} {
		if status, b := a.call("GET", path, nil); status != http.StatusNotFound {
			t.Errorf("GET %s after delete: want 404, got %d %s", path, status, b)
		}
	}
	if status, _ := a.call("DELETE", "/api/knowledge-bases/"+kb.Id.String(), nil); status != http.StatusNotFound {
		t.Errorf("delete twice: want 404, got %d", status)
	}
	testkit.Eventually(t, "the collection and alias are dropped", func() bool {
		status, _ := a.qdrant("GET", "/collections/kb_"+kb.Id.String()+"_v1", nil)
		return status == http.StatusNotFound && a.aliasTarget(kb.Id) == ""
	})
}

func TestTextDocument_AcceptsTheLongestTextTheContractAllows(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	body := kbBody("Long", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 8000
	kb := a.createKB(body)

	text := string([]rune(strings.Repeat("Знак «Железнодорожный переезд». ", 28_200))[:900_000])
	doc := a.addText(kb.Id, "Long", text) // ~1.7 MB of UTF-8, over the default 1 MiB body limit
	if d := a.waitStatus(doc.Id, "ready"); d.ChunkCount < 2 {
		t.Errorf("a long text gives many Chunks, got %d", d.ChunkCount)
	}

	huge := map[string]any{"title": "Huge", "text": strings.Repeat("a", 9<<20)}
	if status, b := a.call("POST", "/api/knowledge-bases/"+kb.Id.String()+"/documents", huge); status != http.StatusRequestEntityTooLarge {
		t.Errorf("over 8 MiB: want 413, got %d %.200s", status, b)
	}
	big := kbBody("Other", kb.EmbeddingModelId)
	big["description"] = strings.Repeat("a", 2<<20)
	if status, _ := a.call("POST", "/api/knowledge-bases", big); status != http.StatusRequestEntityTooLarge {
		t.Errorf("other bodies keep the 1 MiB limit: want 413, got %d", status)
	}
}

func TestTextDocument_WhenQdrantRejectsTheVectorsItFailsWithoutChunks(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Broken", a.embeddingModel(map[string]any{})))
	// Fault injection: the collection vanishes behind the server's back.
	if status, b := a.qdrant("DELETE", "/collections/kb_"+kb.Id.String()+"_v1", nil); status != http.StatusOK {
		t.Fatalf("dropping the collection: %d %s", status, b)
	}

	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "failed")
	if doc.Error == nil || !strings.Contains(*doc.Error, "storing the vectors failed") {
		t.Errorf("want a reason about the vectors, got %v", doc.Error)
	}
	if cs := a.chunks(doc.Id); doc.ChunkCount != 0 || len(cs) != 0 {
		t.Errorf("a failed Document shows no Chunks, got count %d and %+v", doc.ChunkCount, cs)
	}
}

func TestRestart_InterruptedIndexingFailsAndIndexingCutOffByShutdownResumes(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))

	orphan := a.waitStatus(a.addText(kb.Id, "Orphan", signs).Id, "ready")
	// Fault injection: the process died mid-indexing on the last attempt, so no job is left.
	pool, err := pgxpool.New(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(context.Background(), `UPDATE documents SET status = 'indexing' WHERE id = $1`, orphan.Id); err != nil {
		t.Fatal(err)
	}

	release := a.app.OpenAI.HoldEmbeddings() // the old fake keeps serving after the restart
	cut := a.addText(kb.Id, "Cut off", "Знак 2.1 Главная дорога.")
	a.waitStatus(cut.Id, "indexing")
	a.app = a.app.Restart(t) // SIGTERM while the job waits on the embedding Model
	release()

	got := a.waitStatus(orphan.Id, "failed")
	if got.Error == nil || *got.Error != knowledge.InterruptedIndexingReason || got.ChunkCount != 0 {
		t.Errorf("want the orphan failed as interrupted, without Chunks: %+v", got)
	}
	if got := a.waitStatus(cut.Id, "ready"); got.ChunkCount != 1 {
		t.Errorf("the job cut off by the shutdown runs again after the restart: %+v", got)
	}
}

// Below the HTTP seam: a shutdown cancels the job's context, and no restart can make that
// the job's last attempt on demand.
func TestIndexJob_CancelledByShutdownOnItsLastAttemptIsRetriedNotFailed(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")

	pool, err := pgxpool.New(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	key, _ := base64.StdEncoding.DecodeString(testkit.MasterKey)
	providers, err := provider.New(pool, key)
	if err != nil {
		t.Fatal(err)
	}
	kn, err := knowledge.New(pool, providers, vector.New(a.app.QdrantURL), t.TempDir(), extract.Limits{MaxUnzipped: 1 << 20, MaxText: 1 << 20, PDFTimeout: time.Minute, PDFMemory: 1 << 30, MaxPDFImages: 1000, MaxPDFImageBytes: 256 << 20}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = kn.IndexDocument(ctx, doc.Id, true)
	var snooze *rivertype.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Errorf("want the job snoozed to run again at the next start, got %v", err)
	}
	if got := a.document(doc.Id); got.Status != "ready" || got.ChunkCount != 3 {
		t.Errorf("a shutdown must not fail the Document: %+v", got)
	}
}
