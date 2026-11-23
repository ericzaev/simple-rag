package chat_test

import (
	"encoding/json"
	"io"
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
	servicesQuestion = "Какой срок оплаты по договору услуг?"
	secrecy          = "Штраф за разглашение сведений составляет миллион рублей."
	penalty          = "Неустойка за просрочку поставки составляет одну десятую процента в день."
	penaltyQuestion  = "Какая неустойка за просрочку поставки?"
	warranty         = "Гарантийный срок на оборудование составляет 24 месяца."
	warrantyQuestion = "Какой гарантийный срок на оборудование?"
)

// smallEmbedding registers a second embedding Model, with 32-dimension vectors.
func (w world) smallEmbedding() uuid.UUID {
	w.t.Helper()
	w.app.OpenAI.SetEmbeddingDim("fake-embedding-small", 32)
	return testkit.Decode[httpapi.Model](w.t, w.must(http.StatusCreated, "POST", "/api/providers/"+w.provID.String()+"/models",
		map[string]any{"name": "fake-embedding-small", "type": "embedding"})).Id
}

func (w world) kb() httpapi.KnowledgeBase {
	w.t.Helper()
	return testkit.Decode[httpapi.KnowledgeBase](w.t, w.must(http.StatusOK, "GET", "/api/knowledge-bases/"+w.kbID.String(), nil))
}

func (w world) changeModel(modelID uuid.UUID) (int, []byte) {
	w.t.Helper()
	res, b := w.app.Call(w.t, w.c, "PUT", "/api/knowledge-bases/"+w.kbID.String()+"/embedding-model", map[string]any{"embedding_model_id": modelID})
	return res.StatusCode, b
}

func has(retrieved map[uuid.UUID]string, docID uuid.UUID) bool {
	_, ok := retrieved[docID]
	return ok
}

// collections are the names of the Knowledge Base's Qdrant collections, and where its alias points.
func (w world) collections() (names []string, alias string) {
	w.t.Helper()
	get := func(path string, out any) {
		res, err := http.Get(w.app.QdrantURL + path)
		if err != nil {
			w.t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if err := json.Unmarshal(b, out); err != nil {
			w.t.Fatalf("%s: %s", path, b)
		}
	}
	var cs struct {
		Result struct{ Collections []struct{ Name string } }
	}
	get("/collections", &cs)
	prefix := "kb_" + w.kbID.String()
	for _, c := range cs.Result.Collections {
		if strings.HasPrefix(c.Name, prefix) {
			names = append(names, c.Name)
		}
	}
	var as struct {
		Result struct {
			Aliases []struct {
				AliasName      string `json:"alias_name"`
				CollectionName string `json:"collection_name"`
			}
		}
	}
	get("/aliases", &as)
	for _, a := range as.Result.Aliases {
		if a.AliasName == prefix {
			alias = a.CollectionName
		}
	}
	return names, alias
}

// pointsOf counts the Document's vectors in the collection the alias points at.
func (w world) pointsOf(docID uuid.UUID) int {
	w.t.Helper()
	body, _ := json.Marshal(map[string]any{"exact": true, "filter": map[string]any{"must": []any{
		map[string]any{"key": "document_id", "match": map[string]any{"value": docID}},
	}}})
	res, err := http.Post(w.app.QdrantURL+"/collections/kb_"+w.kbID.String()+"/points/count", "application/json", strings.NewReader(string(body)))
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return testkit.Decode[struct{ Result struct{ Count int } }](w.t, b).Result.Count
}

func TestChangingTheEmbeddingModel_ReindexesInTheBackgroundAndKeepsWhatChangedMeanwhile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, sign, secrecy)
	small := w.smallEmbedding()
	docPath := func(id uuid.UUID) string { return "/api/documents/" + id.String() }

	// A Document whose indexing is held until the others are copied: the switch must wait for it.
	release := w.app.OpenAI.HoldEmbeddingsOf("после акта")
	defer release()
	held := testkit.Decode[httpapi.Document](t, w.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+w.kbID.String()+"/documents",
		map[string]any{"title": "Услуги", "text": services}))
	testkit.Eventually(t, "the held Document indexing", func() bool {
		return testkit.Decode[httpapi.Document](t, w.must(http.StatusOK, "GET", docPath(held.Id), nil)).Status == httpapi.DocumentStatusIndexing
	})

	status, b := w.changeModel(small)
	if status != http.StatusAccepted {
		t.Fatalf("changing the Model: want 202, got %d %s", status, b)
	}
	kb := testkit.Decode[httpapi.KnowledgeBase](t, b)
	if kb.Reindex == nil || kb.Reindex.Status != httpapi.ReindexStatusRunning || kb.Reindex.EmbeddingModelId == nil || *kb.Reindex.EmbeddingModelId != small ||
		kb.EmbeddingModelId != w.embID || kb.VectorSize != testkit.EmbeddingDim {
		t.Errorf("a running re-index keeps the old Model until the switch: %+v %+v", kb, kb.Reindex)
	}
	if status, b := w.changeModel(small); status != http.StatusConflict || !strings.Contains(string(b), "reindex_in_progress") {
		t.Errorf("a second change while one runs: want 409 reindex_in_progress, got %d %s", status, b)
	}

	// Every Chunk there was is copied with visible progress; the switch waits for the held Document.
	testkit.Eventually(t, "every Chunk copied", func() bool {
		r := w.kb().Reindex
		return r != nil && r.Total == 3 && r.Done == 3
	})

	// While the re-index runs: a Document added, a Chunk edited, a Document deleted. The new Model
	// is briefly down for the added one: its indexing retries, and the re-index goes on.
	w.app.OpenAI.FailEmbeddingsOf("fake-embedding-small", http.StatusServiceUnavailable)
	added := testkit.Decode[httpapi.Document](t, w.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+w.kbID.String()+"/documents",
		map[string]any{"title": "Неустойка", "text": penalty})).Id
	testkit.Eventually(t, "the new Model refusing the added Document", func() bool {
		return slices.ContainsFunc(w.app.OpenAI.EmbeddingRequests(), func(r testkit.EmbeddingRequest) bool {
			return r.Model == "fake-embedding-small" && slices.Contains(r.Inputs, penalty)
		})
	})
	w.app.OpenAI.FailEmbeddings(0)
	w.ready(added)
	if r := w.kb().Reindex; r == nil || r.Status != httpapi.ReindexStatusRunning {
		t.Fatalf("a passing failure of the new Model leaves the re-index running, got %+v", r)
	}
	edited := w.docs[sign]
	cs := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", docPath(edited)+"/chunks", nil)).Items
	w.must(http.StatusOK, "PATCH", docPath(edited)+"/chunks/"+cs[0].Id.String(), map[string]any{"text": warranty})
	w.must(http.StatusNoContent, "DELETE", docPath(w.docs[secrecy]), nil)

	time.Sleep(1500 * time.Millisecond) // the switch checks every second
	if kb := w.kb(); kb.Reindex == nil || kb.EmbeddingModelId != w.embID {
		t.Fatalf("the switch must wait while a Document of the Knowledge Base is indexed: %+v", kb)
	}
	if _, alias := w.collections(); alias != "kb_"+w.kbID.String()+"_v1" {
		t.Errorf("searches keep the old collection during the re-index, alias points at %q", alias)
	}
	if got := w.retrieved(question); !has(got, w.docs[payment]) {
		t.Errorf("search keeps working during the re-index: want the payment Document, got %v", got)
	}
	if got := w.retrieved(penaltyQuestion); !has(got, added) {
		t.Errorf("a Document added during the re-index is searchable at once, got %v", got)
	}

	release()
	w.ready(held.Id)
	testkit.Eventually(t, "the switch to the new Model", func() bool {
		kb := w.kb()
		return kb.Reindex == nil && kb.EmbeddingModelId == small && kb.VectorSize == 32
	})

	if got := w.retrieved(penaltyQuestion); !has(got, added) {
		t.Errorf("the Document added during the re-index is found after the switch, got %v", got)
	}
	reqs := w.app.OpenAI.EmbeddingRequests()
	if last := reqs[len(reqs)-1]; last.Model != "fake-embedding-small" || last.Inputs[0] != penaltyQuestion {
		t.Errorf("the question is embedded with the new Model after the switch, got %+v", last)
	}
	if got := w.retrieved(warrantyQuestion); got[edited] != warranty {
		t.Errorf("the Chunk edited during the re-index is found by its new text after the switch, got %v", got)
	}
	if got := w.retrieved(servicesQuestion); !has(got, held.Id) {
		t.Errorf("the Document indexed across the switch is found after it, got %v", got)
	}
	if got := w.retrieved(question); !has(got, w.docs[payment]) {
		t.Errorf("a Document copied by the re-index is found after the switch, got %v", got)
	}
	v2 := "kb_" + w.kbID.String() + "_v2"
	testkit.Eventually(t, "the alias on the new collection and the old one dropped", func() bool {
		names, alias := w.collections()
		return alias == v2 && slices.Equal(names, []string{v2})
	})
	if n := w.pointsOf(w.docs[secrecy]); n != 0 {
		t.Errorf("the Document deleted during the re-index left %d vectors in the new collection", n)
	}
}

func TestChangingTheEmbeddingModel_ThatFailsKeepsTheOldModelAndCanBeRetried(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	small := w.smallEmbedding()

	for _, c := range []struct {
		id   uuid.UUID
		code string
	}{{w.chatID, "not_applicable"}, {uuid.New(), "invalid_option"}, {w.embID, "unchanged"}} {
		status, b := w.changeModel(c.id)
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(b), c.code) {
			t.Errorf("changing to %s: want 422 %s, got %d %s", c.id, c.code, status, b)
		}
	}
	if res, b := w.app.Call(t, w.c, "PUT", "/api/knowledge-bases/"+uuid.NewString()+"/embedding-model", map[string]any{"embedding_model_id": small}); res.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown Knowledge Base: want 404, got %d %s", res.StatusCode, b)
	}

	// The copy waits; meanwhile a Document is added and the new Model refuses it.
	release := w.app.OpenAI.HoldEmbeddingsOf("банковских")
	defer release()
	if status, b := w.changeModel(small); status != http.StatusAccepted {
		t.Fatalf("changing the Model: want 202, got %d %s", status, b)
	}
	w.app.OpenAI.FailEmbeddingsOf("fake-embedding-small", http.StatusBadRequest)
	added := w.addText(w.kbID, "Неустойка", penalty) // ready: the new Model's refusal fails the re-index, not the Document
	var kb httpapi.KnowledgeBase
	testkit.Eventually(t, "the re-index failed", func() bool {
		kb = w.kb()
		return kb.Reindex != nil && kb.Reindex.Status == httpapi.ReindexStatusFailed
	})
	// The failed re-index's copy, still waiting, gets a passing error and retries later: by then
	// another re-index runs, which that stale job must leave alone (checked after the retry below).
	w.app.OpenAI.FailEmbeddingsOf("fake-embedding-small", http.StatusServiceUnavailable)
	release()
	time.Sleep(300 * time.Millisecond) // the held copy gets its 503 and is retried in about a second
	w.app.OpenAI.FailEmbeddings(0)
	if r := kb.Reindex; r.Error == nil || !strings.Contains(*r.Error, "fake-embedding-small") || r.EmbeddingModelId != nil ||
		kb.EmbeddingModelId != w.embID || kb.VectorSize != testkit.EmbeddingDim {
		t.Errorf("a failed re-index says why and keeps the old Model: %+v %+v", kb, r)
	}
	testkit.Eventually(t, "only the old collection left after the failure", func() bool {
		names, alias := w.collections()
		return alias == "kb_"+w.kbID.String()+"_v1" && len(names) == 1
	})
	if got := w.retrieved(question); !has(got, w.docs[payment]) {
		t.Errorf("search works after a failed re-index, got %v", got)
	}
	if got := w.retrieved(penaltyQuestion); !has(got, added) {
		t.Errorf("the Document added while the re-index failed is searchable, got %v", got)
	}

	if status, b := w.changeModel(small); status != http.StatusAccepted {
		t.Fatalf("retrying: want 202, got %d %s", status, b)
	}
	testkit.Eventually(t, "the retried switch", func() bool {
		kb := w.kb()
		return kb.Reindex == nil && kb.EmbeddingModelId == small
	})
	if got := w.retrieved(penaltyQuestion); !has(got, added) {
		t.Errorf("search works with the new Model, got %v", got)
	}
	v3 := "kb_" + w.kbID.String() + "_v3" // the retry builds a version never used before
	testkit.Eventually(t, "only "+v3+" left", func() bool {
		names, alias := w.collections()
		return alias == v3 && slices.Equal(names, []string{v3})
	})
}
