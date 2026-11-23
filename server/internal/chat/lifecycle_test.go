package chat_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// retrieved asks q in Preview and returns the text of each retrieved Chunk by its Document.
func (w world) retrieved(q string) map[uuid.UUID]string {
	w.t.Helper()
	w.app.OpenAI.ScriptChat("Ответ [1].") // left queued when nothing is retrieved, which is harmless
	a := w.ask(q)
	if a.end == nil || a.end.Trace == nil {
		w.t.Fatalf("want message_end with a trace, got %+v", a)
	}
	out := map[uuid.UUID]string{}
	for _, c := range a.end.Trace.Chunks {
		out[c.DocumentId] = c.Text
	}
	return out
}

func TestPreview_LeavesOutDisabledDocumentsAndChunksAndFindsAnEditedChunkByItsNewText(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment, services)
	doc := w.docs[payment]
	if _, ok := w.retrieved(question)[doc]; !ok {
		t.Fatal("want the payment Document retrieved first")
	}

	// A disabled Document is left out at once: retrieval checks Postgres, whatever the vectors say.
	w.must(http.StatusOK, "PATCH", "/api/documents/"+doc.String(), map[string]any{"enabled": false})
	if got := w.retrieved(question); len(got) == 0 || got[doc] != "" {
		t.Errorf("a disabled Document is not retrieved, the other still is: %v", got)
	}
	w.must(http.StatusOK, "PATCH", "/api/documents/"+doc.String(), map[string]any{"enabled": true})
	testkit.Eventually(t, "the enabled Document is retrieved again", func() bool { return w.retrieved(question)[doc] != "" })

	// So is a disabled Chunk.
	chunk := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+doc.String()+"/chunks", nil)).Items[0]
	path := "/api/documents/" + doc.String() + "/chunks/" + chunk.Id.String()
	w.must(http.StatusOK, "PATCH", path, map[string]any{"enabled": false})
	if got := w.retrieved(question); got[doc] != "" {
		t.Errorf("a disabled Chunk is not retrieved: %v", got)
	}
	w.must(http.StatusOK, "PATCH", path, map[string]any{"enabled": true})
	testkit.Eventually(t, "the enabled Chunk is retrieved again", func() bool { return w.retrieved(question)[doc] != "" })

	// An edited Chunk is found by its new text once it is re-embedded.
	w.must(http.StatusOK, "PATCH", path, map[string]any{"text": sign})
	testkit.Eventually(t, "the edited Chunk is found by its new text", func() bool {
		return w.retrieved("Что обозначает дорожный знак 1.13?")[doc] == sign
	})
}

// With top_k 1 a search looks at most 8 vectors deep. A Document with ten Chunks closer to the
// question than another Document's fills all eight, so the other is found only once their vectors
// are out of search: a disabled Document or Chunk whose vectors stayed searchable would leave the
// answer without context.
func TestPreview_ADisabledDocumentsOrChunksVectorsLeaveSearchSoOthersTakeTheirPlace(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	kb := w.newKB(w.embID, "Пункты", 0.4, 40) // one Chunk per paragraph below, the other text whole
	other := w.addText(kb, "Другой", "Срок оплаты по договору поставки: тридцать рабочих дней.")
	w.attach(1, kb)
	var paragraphs []string
	for i := 1; i <= 10; i++ {
		paragraphs = append(paragraphs, fmt.Sprintf("Срок оплаты по договору поставки, пункт %d.", i))
	}
	top := func() uuid.UUID {
		for id := range w.retrieved(question) {
			return id
		}
		return uuid.Nil
	}

	// Disabled while indexing: the vectors the job writes afterwards are out of search too.
	release := w.app.OpenAI.HoldEmbeddings()
	defer release()
	many := testkit.Decode[httpapi.Document](t, w.must(http.StatusAccepted, "POST", "/api/knowledge-bases/"+kb.String()+"/documents",
		map[string]any{"title": "Пункты", "text": strings.Join(paragraphs, "\n\n")})).Id
	status := func() httpapi.DocumentStatus {
		return testkit.Decode[httpapi.Document](t, w.must(http.StatusOK, "GET", "/api/documents/"+many.String(), nil)).Status
	}
	testkit.Eventually(t, "indexing", func() bool { return status() == "indexing" })
	w.must(http.StatusOK, "PATCH", "/api/documents/"+many.String(), map[string]any{"enabled": false})
	release()
	testkit.Eventually(t, "disabled once indexed", func() bool { return status() == "disabled" })
	testkit.Eventually(t, "the other Document is found", func() bool { return top() == other })

	w.must(http.StatusOK, "PATCH", "/api/documents/"+many.String(), map[string]any{"enabled": true})
	testkit.Eventually(t, "the enabled Document is found first again", func() bool { return top() == many })

	chunks := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+many.String()+"/chunks", nil)).Items
	if len(chunks) != len(paragraphs) {
		t.Fatalf("want a Chunk per paragraph, got %d", len(chunks))
	}
	for _, c := range chunks {
		w.must(http.StatusOK, "PATCH", "/api/documents/"+many.String()+"/chunks/"+c.Id.String(), map[string]any{"enabled": false})
	}
	testkit.Eventually(t, "with every Chunk disabled the other Document is found", func() bool { return top() == other })
	for _, c := range chunks {
		w.must(http.StatusOK, "PATCH", "/api/documents/"+many.String()+"/chunks/"+c.Id.String(), map[string]any{"enabled": true})
	}
	testkit.Eventually(t, "the enabled Chunks are found first again", func() bool { return top() == many })
}
