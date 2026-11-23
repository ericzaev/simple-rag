package provider_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

const longKey = "sk-proj-0123456789abcdef3f2a"

type client struct {
	t   *testing.T
	app *testkit.App
	c   *http.Client
}

func newAdmin(t *testing.T) client {
	t.Helper()
	app := testkit.NewApp(t)
	return client{t, app, app.SetupAdmin(t)}
}

func (c client) call(method, path string, body any) (int, []byte) {
	c.t.Helper()
	res, b := c.app.Call(c.t, c.c, method, path, body)
	return res.StatusCode, b
}

// must calls and fails the test unless the status is want.
func (c client) must(want int, method, path string, body any) []byte {
	c.t.Helper()
	status, b := c.call(method, path, body)
	if status != want {
		c.t.Fatalf("%s %s: want %d, got %d %s", method, path, want, status, b)
	}
	return b
}

func (c client) createProvider(body map[string]any) httpapi.Provider {
	c.t.Helper()
	return testkit.Decode[httpapi.Provider](c.t, c.must(http.StatusCreated, "POST", "/api/providers", body))
}

func (c client) providers() []httpapi.Provider {
	c.t.Helper()
	return testkit.Decode[httpapi.ProviderList](c.t, c.must(http.StatusOK, "GET", "/api/providers", nil)).Items
}

func (c client) createModel(providerID uuid.UUID, body map[string]any) httpapi.Model {
	c.t.Helper()
	return testkit.Decode[httpapi.Model](c.t, c.must(http.StatusCreated, "POST", "/api/providers/"+providerID.String()+"/models", body))
}

func errorOf(t *testing.T, body []byte) httpapi.Error {
	t.Helper()
	e := testkit.Decode[httpapi.Error](t, body)
	if e.Error.RequestId == "" {
		t.Errorf("error body has no request_id: %s", body)
	}
	return e
}

func fieldCodes(t *testing.T, body []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, e := range testkit.Decode[httpapi.ValidationErrors](t, body).Errors {
		out[e.Field] = e.Code
	}
	return out
}

func mask(p httpapi.Provider) string {
	if p.ApiKeyMask == nil {
		return "<none>"
	}
	return *p.ApiKeyMask
}

func TestProviders_AdminCreatesEditsAndDeletesSeveral(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)

	openai := a.createProvider(map[string]any{"name": "OpenAI", "base_url": "https://api.openai.com/v1/", "api_key": longKey})
	vllm := a.createProvider(map[string]any{"name": "vLLM", "base_url": "http://vllm:8000/v1"})
	if openai.BaseUrl != "https://api.openai.com/v1" {
		t.Errorf("trailing slash should be dropped, got %q", openai.BaseUrl)
	}
	got := a.providers()
	if len(got) != 2 || got[0].Name != "OpenAI" || got[1].Name != "vLLM" || got[0].ModelCount != 0 { // before Spaced is added
		t.Fatalf("want OpenAI and vLLM, oldest first: %+v", got)
	}

	status, b := a.call("POST", "/api/providers", map[string]any{"name": "OpenAI", "base_url": "http://other/v1"})
	if e := errorOf(t, b); status != http.StatusConflict || e.Error.Code != "name_taken" || e.Error.ExistingId == nil || *e.Error.ExistingId != openai.Id {
		t.Errorf("duplicate name: want 409 name_taken with existing_id %s, got %d %s", openai.Id, status, b)
	}
	if status, b := a.call("POST", "/api/providers", map[string]any{"name": "", "base_url": "ftp://x"}); status != http.StatusUnprocessableEntity ||
		!maps(fieldCodes(t, b), map[string]string{"name": "too_short", "base_url": "invalid_format"}) {
		t.Errorf("invalid provider: want 422 on name and base_url, got %d %s", status, b)
	}
	for _, method := range []string{"POST /api/providers", "PUT /api/providers/" + vllm.Id.String()} {
		m, path, _ := strings.Cut(method, " ")
		if status, b := a.call(m, path, map[string]any{"name": "   ", "base_url": "http://x"}); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["name"] != "required" {
			t.Errorf("%s with a blank name: want 422 name required, got %d %s", method, status, b)
		}
	}
	if p := a.createProvider(map[string]any{"name": "  Spaced  ", "base_url": "http://spaced"}); p.Name != "Spaced" {
		t.Errorf("names are trimmed, got %q", p.Name)
	}

	renamed := testkit.Decode[httpapi.Provider](t, a.must(http.StatusOK, "PUT", "/api/providers/"+vllm.Id.String(), map[string]any{"name": "vLLM local", "base_url": "http://vllm:9000/v1"}))
	if renamed.Name != "vLLM local" || renamed.BaseUrl != "http://vllm:9000/v1" {
		t.Errorf("update: %+v", renamed)
	}
	if status, b := a.call("PUT", "/api/providers/"+vllm.Id.String(), map[string]any{"name": "OpenAI", "base_url": "http://vllm:9000/v1"}); status != http.StatusConflict || errorOf(t, b).Error.Code != "name_taken" {
		t.Errorf("rename onto a taken name: want 409 name_taken, got %d %s", status, b)
	}
	if status, b := a.call("PUT", "/api/providers/"+uuid.NewString(), map[string]any{"name": "x", "base_url": "http://x"}); status != http.StatusNotFound || errorOf(t, b).Error.Code != "not_found" {
		t.Errorf("update unknown: want 404, got %d %s", status, b)
	}

	a.createModel(openai.Id, map[string]any{"name": "gpt-4o", "type": "chat"})
	a.must(http.StatusNoContent, "DELETE", "/api/providers/"+openai.Id.String(), nil)
	if got := a.providers(); len(got) != 2 || got[0].Id != vllm.Id {
		t.Errorf("after delete want vLLM and Spaced, got %+v", got)
	}
	if status, _ := a.call("GET", "/api/providers/"+openai.Id.String()+"/models", nil); status != http.StatusNotFound {
		t.Errorf("models of a deleted provider: want 404, got %d", status)
	}
	if status, _ := a.call("DELETE", "/api/providers/"+openai.Id.String(), nil); status != http.StatusNotFound {
		t.Errorf("delete twice: want 404, got %d", status)
	}
}

func maps(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestProviderKeys_AreStoredEncryptedAndOnlyEverShownMasked(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	a.app.OpenAI.RequireAPIKey(longKey)
	var bodies [][]byte
	keep := func(b []byte) []byte { bodies = append(bodies, b); return b }

	p := testkit.Decode[httpapi.Provider](t, keep(a.must(http.StatusCreated, "POST", "/api/providers", map[string]any{"name": "OpenAI", "base_url": a.app.OpenAI.URL, "api_key": longKey})))
	if mask(p) != "sk-…3f2a" {
		t.Errorf("want mask sk-…3f2a, got %s", mask(p))
	}
	short := a.createProvider(map[string]any{"name": "Ollama", "base_url": "http://ollama:11434/v1", "api_key": "ollama"})
	none := a.createProvider(map[string]any{"name": "Local", "base_url": "http://local/v1", "api_key": ""})
	if mask(short) != "…" || mask(none) != "<none>" {
		t.Errorf("short key should mask to …, empty to null: %s %s", mask(short), mask(none))
	}
	keep(a.must(http.StatusOK, "GET", "/api/providers", nil))

	path := "/api/providers/" + p.Id.String()
	kept := testkit.Decode[httpapi.Provider](t, keep(a.must(http.StatusOK, "PUT", path, map[string]any{"name": "OpenAI main", "base_url": a.app.OpenAI.URL})))
	if mask(kept) != "sk-…3f2a" {
		t.Errorf("omitting api_key keeps it, got %s", mask(kept))
	}
	if r := testkit.Decode[httpapi.ConnectionTestResult](t, keep(a.must(http.StatusOK, "POST", path+"/test-connection", nil))); !r.Ok {
		t.Errorf("the kept key still works: %+v", r)
	}

	// A stored key is never sent to a new host.
	status, b := a.call("PUT", path, map[string]any{"name": "OpenAI main", "base_url": "http://elsewhere/v1"})
	if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["api_key"] != "required" {
		t.Errorf("base_url change without api_key: want 422 api_key required, got %d %s", status, b)
	}
	replaced := testkit.Decode[httpapi.Provider](t, a.must(http.StatusOK, "PUT", path, map[string]any{"name": "OpenAI main", "base_url": a.app.OpenAI.URL, "api_key": "sk-another-key-that-is-long-9b1c"}))
	if mask(replaced) != "sk-…9b1c" {
		t.Errorf("replaced key: want sk-…9b1c, got %s", mask(replaced))
	}
	cleared := testkit.Decode[httpapi.Provider](t, a.must(http.StatusOK, "PUT", path, map[string]any{"name": "OpenAI main", "base_url": "http://elsewhere/v1", "api_key": ""}))
	if mask(cleared) != "<none>" {
		t.Errorf(`api_key "" clears it, got %s`, mask(cleared))
	}

	for _, b := range bodies {
		if bytes.Contains(b, []byte(longKey)) || bytes.Contains(b, []byte("0123456789")) {
			t.Errorf("a response leaks the key: %s", b)
		}
	}

	// At rest: a database dump holds neither the key nor any long piece of it.
	conn, err := pgx.Connect(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var stored []byte
	if err := conn.QueryRow(context.Background(), `SELECT api_key FROM model_providers WHERE id = $1`, short.Id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) < len("ollama")+16 || bytes.Contains(stored, []byte("ollama")) {
		t.Errorf("stored key is not AES-GCM ciphertext: %q", stored)
	}
}

func TestTestConnection_ReportsSuccessOrTheUpstreamError(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	fake := a.app.OpenAI
	fake.RequireAPIKey(longKey)
	test := func(body map[string]any) httpapi.ConnectionTestResult {
		t.Helper()
		return testkit.Decode[httpapi.ConnectionTestResult](t, a.must(http.StatusOK, "POST", "/api/providers/test-connection", body))
	}

	if r := test(map[string]any{"base_url": fake.URL, "api_key": longKey}); !r.Ok || r.Models == nil || !slices.Contains(*r.Models, "fake-chat") {
		t.Errorf("good key: want ok with the model list, got %+v", r)
	}
	r := test(map[string]any{"base_url": fake.URL, "api_key": "sk-wrong"})
	if r.Ok || r.Status == nil || *r.Status != http.StatusUnauthorized || r.Message == nil || !strings.Contains(*r.Message, "Incorrect API key") {
		t.Errorf("wrong key: want not ok, 401 and the upstream message, got %+v", r)
	}
	if r := test(map[string]any{"base_url": fake.URL}); r.Ok || r.Status == nil || *r.Status != http.StatusUnauthorized {
		t.Errorf("no key: want 401, got %+v", r)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := "http://" + ln.Addr().String() + "/v1"
	ln.Close()
	if r := test(map[string]any{"base_url": closed, "api_key": longKey}); r.Ok || r.Status != nil || r.Message == nil || *r.Message == "" {
		t.Errorf("unreachable: want not ok with a reason and no status, got %+v", r)
	}

	saved := a.createProvider(map[string]any{"name": "Fake", "base_url": fake.URL, "api_key": longKey})
	if r := testkit.Decode[httpapi.ConnectionTestResult](t, a.must(http.StatusOK, "POST", "/api/providers/"+saved.Id.String()+"/test-connection", nil)); !r.Ok {
		t.Errorf("saved provider: want ok with its stored key, got %+v", r)
	}
	if status, _ := a.call("POST", "/api/providers/"+uuid.NewString()+"/test-connection", nil); status != http.StatusNotFound {
		t.Errorf("unknown provider: want 404, got %d", status)
	}

	fake.Stall()
	if r := test(map[string]any{"base_url": fake.URL, "api_key": longKey}); r.Ok || r.Status != nil || r.Message == nil || !strings.Contains(*r.Message, "timed out") {
		t.Errorf("hanging provider: want a timeout, got %+v", r)
	}
}

func TestModels_RegisteredWithOneTypeAndFittingCapabilities(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	p := a.createProvider(map[string]any{"name": "OpenAI", "base_url": "https://api.openai.com/v1"})
	models := "/api/providers/" + p.Id.String() + "/models"

	chat := a.createModel(p.Id, map[string]any{"name": "gpt-4o", "type": "chat", "structured_output": true, "stream_usage": true})
	emb := a.createModel(p.Id, map[string]any{"name": "text-embedding-3-small", "type": "embedding", "max_input_tokens": 8191})
	stt := a.createModel(p.Id, map[string]any{"name": "whisper-1", "type": "speech-to-text"})
	if chat.Type != httpapi.Chat || !chat.StructuredOutput || !chat.StreamUsage || chat.MaxInputTokens != nil || chat.MaxFileSizeBytes != nil {
		t.Errorf("chat: %+v", chat)
	}
	if emb.Type != httpapi.Embedding || emb.MaxInputTokens == nil || *emb.MaxInputTokens != 8191 || emb.StructuredOutput {
		t.Errorf("embedding: %+v", emb)
	}
	if stt.Type != httpapi.SpeechToText || stt.MaxFileSizeBytes == nil || *stt.MaxFileSizeBytes != 25<<20 {
		t.Errorf("speech-to-text should default to 25 MB: %+v", stt)
	}
	if len(chat.UsedBy) != 0 {
		t.Errorf("nothing uses a fresh Model: %+v", chat.UsedBy)
	}

	list := testkit.Decode[httpapi.ModelList](t, a.must(http.StatusOK, "GET", models, nil)).Items
	if len(list) != 3 || list[0].Id != chat.Id || list[2].Id != stt.Id {
		t.Errorf("list, oldest first: %+v", list)
	}
	if got := a.providers()[0].ModelCount; got != 3 {
		t.Errorf("model_count: want 3, got %d", got)
	}

	for _, tc := range []struct {
		name string
		body map[string]any
		want map[string]string
	}{
		{"chat with embedding and stt limits", map[string]any{"name": "x", "type": "chat", "max_input_tokens": 10, "max_file_size_bytes": 10},
			map[string]string{"max_input_tokens": "not_applicable", "max_file_size_bytes": "not_applicable"}},
		{"embedding with chat flags", map[string]any{"name": "x", "type": "embedding", "structured_output": true, "stream_usage": true},
			map[string]string{"structured_output": "not_applicable", "stream_usage": "not_applicable"}},
		{"speech-to-text with tokens", map[string]any{"name": "x", "type": "speech-to-text", "max_input_tokens": 10},
			map[string]string{"max_input_tokens": "not_applicable"}},
		{"unknown type", map[string]any{"name": "x", "type": "rerank"}, map[string]string{"type": "invalid_option"}},
		{"no type", map[string]any{"name": "x"}, map[string]string{"type": "required"}},
		{"blank name and a misfit", map[string]any{"name": " ", "type": "chat", "max_input_tokens": 10},
			map[string]string{"name": "required", "max_input_tokens": "not_applicable"}},
		{"zero limit", map[string]any{"name": "x", "type": "embedding", "max_input_tokens": 0}, map[string]string{"max_input_tokens": "out_of_range"}},
	} {
		status, b := a.call("POST", models, tc.body)
		if got := fieldCodes(t, b); status != http.StatusUnprocessableEntity || !maps(got, tc.want) {
			t.Errorf("%s: want 422 %v, got %d %s", tc.name, tc.want, status, b)
		}
	}

	status, b := a.call("POST", models, map[string]any{"name": "gpt-4o", "type": "chat"})
	if e := errorOf(t, b); status != http.StatusConflict || e.Error.Code != "name_taken" || *e.Error.ExistingId != chat.Id {
		t.Errorf("duplicate model name: want 409 name_taken, got %d %s", status, b)
	}
	if status, _ := a.call("POST", "/api/providers/"+uuid.NewString()+"/models", map[string]any{"name": "x", "type": "chat"}); status != http.StatusNotFound {
		t.Errorf("unknown provider: want 404, got %d", status)
	}

	updated := testkit.Decode[httpapi.Model](t, a.must(http.StatusOK, "PUT", "/api/models/"+chat.Id.String(), map[string]any{"name": "gpt-4o-2024", "structured_output": false, "stream_usage": true}))
	if updated.Name != "gpt-4o-2024" || updated.StructuredOutput || !updated.StreamUsage || updated.Type != httpapi.Chat {
		t.Errorf("update: %+v", updated)
	}
	if status, b := a.call("PUT", "/api/models/"+stt.Id.String(), map[string]any{"name": "whisper-1", "stream_usage": true}); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["stream_usage"] != "not_applicable" {
		t.Errorf("update with a misfit capability: want 422, got %d %s", status, b)
	}
	if status, b := a.call("PUT", "/api/models/"+stt.Id.String(), map[string]any{"name": "whisper-1", "type": "chat"}); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["type"] != "unknown_field" {
		t.Errorf("the type cannot change: want 422, got %d %s", status, b)
	}
	if status, _ := a.call("PUT", "/api/models/"+uuid.NewString(), map[string]any{"name": "x"}); status != http.StatusNotFound {
		t.Errorf("update unknown model: want 404, got %d", status)
	}

	a.must(http.StatusNoContent, "DELETE", "/api/models/"+emb.Id.String(), nil)
	if status, _ := a.call("DELETE", "/api/models/"+emb.Id.String(), nil); status != http.StatusNotFound {
		t.Errorf("delete twice: want 404, got %d", status)
	}
}

// Plants a referencing table the usage list doesn't know, to show the RESTRICT
// backstop alone still turns into 409 in_use.
func TestDeletingAModelInUse_IsRefusedEvenWhenOnlyTheDatabaseKnows(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	p := a.createProvider(map[string]any{"name": "OpenAI", "base_url": "https://api.openai.com/v1"})
	m := a.createModel(p.Id, map[string]any{"name": "text-embedding-3-small", "type": "embedding"})

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE TABLE planted (model_id uuid REFERENCES models (id) ON DELETE RESTRICT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO planted VALUES ($1)`, m.Id); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/api/models/" + m.Id.String(), "/api/providers/" + p.Id.String()} {
		status, b := a.call("DELETE", path, nil)
		if e := errorOf(t, b); status != http.StatusConflict || e.Error.Code != "in_use" || e.Error.UsedBy == nil {
			t.Errorf("DELETE %s: want 409 in_use with used_by, got %d %s", path, status, b)
		}
	}
	if list := testkit.Decode[httpapi.ModelList](t, a.must(http.StatusOK, "GET", "/api/providers/"+p.Id.String()+"/models", nil)).Items; len(list) != 1 {
		t.Errorf("the refused deletes must change nothing, got %+v", list)
	}
}

func TestRotateMasterKey_ReencryptsEveryProviderKey(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	fake := a.app.OpenAI
	fake.RequireAPIKey(longKey)
	ids := []uuid.UUID{
		a.createProvider(map[string]any{"name": "One", "base_url": fake.URL, "api_key": longKey}).Id,
		a.createProvider(map[string]any{"name": "Two", "base_url": fake.URL, "api_key": longKey}).Id,
	}
	a.createProvider(map[string]any{"name": "Keyless", "base_url": "http://local/v1"})
	if err := a.app.Stop(); err != nil {
		t.Fatal(err)
	}

	const newKey = "bmV3LW1hc3Rlci1rZXktYWxzby0zMi1ieXRlcy1vayE="
	rotate := func(oldKey, newKey string) (string, error) {
		cmd := exec.Command(testkit.Binary(t), "rotate-master-key")
		cmd.Env = append(os.Environ(), "DATABASE_URL="+a.app.DatabaseURL, "OLD_MASTER_KEY="+oldKey, "NEW_MASTER_KEY="+newKey)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := rotate(newKey, testkit.MasterKey); err == nil {
		t.Fatalf("rotating with the wrong old key must fail: %s", out)
	}
	if out, err := rotate(testkit.MasterKey, "dG9vLXNob3J0"); err == nil {
		t.Fatalf("a new key that is not 32 bytes must be refused: %s", out)
	}
	if out, err := rotate(testkit.MasterKey, newKey); err != nil {
		t.Fatalf("rotate: %v\n%s", err, out)
	}

	b := client{t, a.app.Restart(t, "MASTER_KEY="+newKey), nil}
	b.c = b.app.Client()
	if res, body := b.app.Call(t, b.c, "POST", "/api/auth/login", map[string]string{"email": "admin@example.com", "password": "correct horse battery"}); res.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", res.StatusCode, body)
	}
	for _, id := range ids {
		r := testkit.Decode[httpapi.ConnectionTestResult](t, b.must(http.StatusOK, "POST", "/api/providers/"+id.String()+"/test-connection", nil))
		if !r.Ok {
			t.Errorf("provider %s under the new master key: %+v", id, r)
		}
	}
}

func TestDeletingOrRenamingAnEmbeddingModelUsedByAKnowledgeBase_IsRefusedWithIt(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	p := a.createProvider(map[string]any{"name": "Fake", "base_url": a.app.OpenAI.URL})
	m := a.createModel(p.Id, map[string]any{"name": "fake-embedding", "type": "embedding"})
	kb := testkit.Decode[httpapi.KnowledgeBase](t, a.must(http.StatusCreated, "POST", "/api/knowledge-bases", map[string]any{
		"name": "Contracts", "embedding_model_id": m.Id, "chunk_size": 256, "chunk_overlap": 0, "separator": "paragraph", "score_threshold": 0.5,
	}))
	want := []httpapi.ModelUsage{{Kind: "knowledge_base", Id: kb.Id, Name: "Contracts"}}

	for _, path := range []string{"/api/models/" + m.Id.String(), "/api/providers/" + p.Id.String()} {
		status, b := a.call("DELETE", path, nil)
		if e := errorOf(t, b); status != http.StatusConflict || e.Error.Code != "in_use" || e.Error.UsedBy == nil || !slices.Equal(*e.Error.UsedBy, want) {
			t.Errorf("DELETE %s: want 409 in_use used_by %+v, got %d %s", path, want, status, b)
		}
	}
	if list := testkit.Decode[httpapi.ModelList](t, a.must(http.StatusOK, "GET", "/api/providers/"+p.Id.String()+"/models", nil)).Items; len(list) != 1 || !slices.Equal(list[0].UsedBy, want) {
		t.Errorf("the Model's used_by should list the Knowledge Base: %+v", list)
	}

	// Renaming would point the stored vectors at another upstream model; other changes are fine.
	status, b := a.call("PUT", "/api/models/"+m.Id.String(), map[string]any{"name": "text-embedding-3-large"})
	if e := errorOf(t, b); status != http.StatusConflict || e.Error.Code != "in_use" || e.Error.UsedBy == nil || !slices.Equal(*e.Error.UsedBy, want) {
		t.Errorf("renaming an indexed Model: want 409 in_use used_by %+v, got %d %s", want, status, b)
	}
	if got := testkit.Decode[httpapi.Model](t, a.must(http.StatusOK, "PUT", "/api/models/"+m.Id.String(), map[string]any{"name": "fake-embedding", "max_input_tokens": 8191})); got.MaxInputTokens == nil || *got.MaxInputTokens != 8191 {
		t.Errorf("changing capabilities without renaming is allowed: %+v", got)
	}
	a.must(http.StatusOK, "PUT", "/api/providers/"+p.Id.String(), map[string]any{"name": "Fake", "base_url": "http://other-host:8000/v1"})

	a.must(http.StatusNoContent, "DELETE", "/api/knowledge-bases/"+kb.Id.String(), nil)
	a.must(http.StatusOK, "PUT", "/api/models/"+m.Id.String(), map[string]any{"name": "text-embedding-3-large"})
	a.must(http.StatusNoContent, "DELETE", "/api/models/"+m.Id.String(), nil)
	a.must(http.StatusNoContent, "DELETE", "/api/providers/"+p.Id.String(), nil)
}

func TestModelPicker_ListsModelsOfEveryProviderFilteredByType(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	p1 := a.createProvider(map[string]any{"name": "OpenAI", "base_url": "https://api.openai.com/v1"})
	p2 := a.createProvider(map[string]any{"name": "Local", "base_url": "http://ollama:11434/v1"})
	e1 := a.createModel(p1.Id, map[string]any{"name": "text-embedding-3-small", "type": "embedding"})
	a.createModel(p1.Id, map[string]any{"name": "gpt-4o-mini", "type": "chat"})
	e2 := a.createModel(p2.Id, map[string]any{"name": "bge-m3", "type": "embedding"})

	ids := func(ms []httpapi.Model) []uuid.UUID {
		out := make([]uuid.UUID, len(ms))
		for i, m := range ms {
			out[i] = m.Id
		}
		return out
	}
	got := testkit.Decode[httpapi.ModelList](t, a.must(http.StatusOK, "GET", "/api/models?type=embedding", nil)).Items
	if !slices.Equal(ids(got), []uuid.UUID{e1.Id, e2.Id}) || got[1].ProviderId != p2.Id {
		t.Errorf("want both embedding Models, oldest first: %+v", got)
	}
	if all := testkit.Decode[httpapi.ModelList](t, a.must(http.StatusOK, "GET", "/api/models", nil)).Items; len(all) != 3 {
		t.Errorf("without a type every Model is listed: %+v", all)
	}
	if status, b := a.call("GET", "/api/models?type=rerank", nil); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["type"] != "invalid_option" {
		t.Errorf("unknown type: want 422, got %d %s", status, b)
	}
}
