package knowledge_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/chunk"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/jobs"
	"rag-assistant/server/internal/testkit"
)

func (c client) patchDocument(id uuid.UUID, body map[string]any) httpapi.Document {
	c.t.Helper()
	return testkit.Decode[httpapi.Document](c.t, c.must(http.StatusOK, "PATCH", "/api/documents/"+id.String(), body))
}

func (c client) patchChunk(docID, chunkID uuid.UUID, body map[string]any) (int, []byte) {
	c.t.Helper()
	return c.call("PATCH", "/api/documents/"+docID.String()+"/chunks/"+chunkID.String(), body)
}

func listIDs(t *testing.T, body []byte) []uuid.UUID {
	t.Helper()
	var ids []uuid.UUID
	for _, d := range testkit.Decode[httpapi.DocumentPage](t, body).Items {
		ids = append(ids, d.Id)
	}
	return ids
}

func TestDisablingADocument_ShowsDisabledWithoutReembeddingAndEnablingMakesItReadyAgain(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")
	other := a.waitStatus(a.addText(kb.Id, "Other", "Знак 2.1 Главная дорога.").Id, "ready")
	cs := a.chunks(doc.Id)
	embedded := len(a.app.OpenAI.EmbeddingInputs())

	got := a.patchDocument(doc.Id, map[string]any{"enabled": false})
	if got.Status != "disabled" || got.Enabled || got.ChunkCount != len(cs) {
		t.Errorf("a disabled Document shows disabled and keeps its Chunks: %+v", got)
	}
	list := "/api/knowledge-bases/" + kb.Id.String() + "/documents?status="
	if ids := listIDs(t, a.must(http.StatusOK, "GET", list+"disabled", nil)); !slices.Equal(ids, []uuid.UUID{doc.Id}) {
		t.Errorf("status=disabled lists the disabled Document only, got %v", ids)
	}
	if ids := listIDs(t, a.must(http.StatusOK, "GET", list+"ready", nil)); !slices.Equal(ids, []uuid.UUID{other.Id}) {
		t.Errorf("status=ready leaves the disabled Document out, got %v", ids)
	}

	// Metadata and enabled in one patch, and enabling again.
	got = a.patchDocument(doc.Id, map[string]any{"enabled": true, "metadata": map[string]any{}})
	if got.Status != "ready" || !got.Enabled {
		t.Errorf("an enabled Document is ready again: %+v", got)
	}
	if n := len(a.app.OpenAI.EmbeddingInputs()); n != embedded {
		t.Errorf("disabling and enabling never re-embeds: %d more embedding inputs", n-embedded)
	}

	if status, b := a.call("PATCH", "/api/documents/"+doc.Id.String(), map[string]any{}); status != http.StatusUnprocessableEntity {
		t.Errorf("an empty patch: want 422, got %d %s", status, b)
	}
	if status, _ := a.call("PATCH", "/api/documents/"+uuid.NewString(), map[string]any{"enabled": false}); status != http.StatusNotFound {
		t.Errorf("an unknown Document: want 404, got %d", status)
	}
}

func TestDisablingAChunk_KeepsItsTextAndOutlastsADocumentToggleAndAReindexWithoutReembedding(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")
	cs := a.chunks(doc.Id)
	if len(cs) != 3 || !cs[1].Enabled {
		t.Fatalf("want 3 enabled Chunks, got %+v", cs)
	}
	embedded := len(a.app.OpenAI.EmbeddingInputs())

	status, b := a.patchChunk(doc.Id, cs[1].Id, map[string]any{"enabled": false})
	if status != http.StatusOK {
		t.Fatalf("disabling a Chunk: want 200, got %d %s", status, b)
	}
	if got := testkit.Decode[httpapi.Chunk](t, b); got.Enabled || got.Text != cs[1].Text || got.TextHash != cs[1].TextHash {
		t.Errorf("a disabled Chunk keeps its text: %+v", got)
	}
	if got := a.chunks(doc.Id); got[1].Enabled || !got[0].Enabled {
		t.Errorf("the list shows which Chunk is disabled: %+v", got)
	}
	if d := a.document(doc.Id); d.Status != "ready" {
		t.Errorf("disabling one Chunk leaves the Document ready, got %s", d.Status)
	}

	a.patchDocument(doc.Id, map[string]any{"enabled": false})
	a.patchDocument(doc.Id, map[string]any{"enabled": true})
	if got := a.chunks(doc.Id); got[1].Enabled {
		t.Errorf("a Document toggle leaves its Chunks' own flags alone: %+v", got[1])
	}

	reindex(t, a.app, doc.Id) // same text: the disabled Chunk stays disabled
	if got := a.chunks(doc.Id); got[1].Enabled {
		t.Errorf("a re-index of the same text keeps the Chunk disabled: %+v", got[1])
	}

	a.patchChunk(doc.Id, cs[1].Id, map[string]any{"enabled": true})
	if n := len(a.app.OpenAI.EmbeddingInputs()) - embedded; n != len(cs) {
		t.Errorf("only the re-index embeds (%d inputs), got %d", len(cs), n)
	}
}

func TestEditingAChunk_ReembedsItsNewTextAndKeepsOnlyTheDocumentsOwnImageMarkers(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	captions := []string{"3.1 Въезд запрещён", "3.2 Движение запрещено"}
	doc := a.waitStatus(a.mustUpload(kb.Id, "signs.docx", signsDocx(t, captions, [][]byte{testkit.PNG(t, 2, 2, 41), testkit.PNG(t, 2, 2, 42)})).Id, "ready")
	img := markerAfter(t, a.text(doc.Id), captions[0])
	cs := a.chunks(doc.Id)
	i := slices.IndexFunc(cs, func(c httpapi.Chunk) bool { return strings.Contains(c.Text, extract.MarkerOf(img)) })
	if i < 0 {
		t.Fatalf("no Chunk holds the marker of %s: %+v", img, cs)
	}
	target := cs[i]

	// The marker moves to the end of a rewritten text.
	text := "3.1 Въезд всех транспортных средств запрещён.\n" + extract.MarkerOf(img)
	status, b := a.patchChunk(doc.Id, target.Id, map[string]any{"text": text})
	if status != http.StatusOK {
		t.Fatalf("editing a Chunk: want 200, got %d %s", status, b)
	}
	got := testkit.Decode[httpapi.Chunk](t, b)
	if got.Text != text || got.Id != target.Id || got.Position != target.Position || !got.Enabled ||
		got.TextHash != normHash(text) || got.TokenCount != chunk.Tokens(text) {
		t.Errorf("the edited Chunk: %+v", got)
	}
	if after := a.chunks(doc.Id); after[i].Text != text {
		t.Errorf("the list shows the edit: %+v", after[i])
	}
	testkit.Eventually(t, "the new text is embedded, without its marker", func() bool {
		return slices.Contains(a.app.OpenAI.EmbeddingInputs(), "3.1 Въезд всех транспортных средств запрещён.")
	})
	if res, _ := a.image(img, nil); res.StatusCode != http.StatusOK {
		t.Errorf("the Image of a kept marker is still served, got %d", res.StatusCode)
	}

	for name, tc := range map[string]struct {
		text, code string
	}{
		"a marker of no Image":       {"Текст " + extract.MarkerOf(uuid.New()), "unknown_image"},
		"over twice the chunk size":  {strings.Repeat("слово ", 60), "too_long"}, // the Model has no max input
		"nothing but a marker":       {extract.MarkerOf(img), "required"},
		"only whitespace and marker": {"  \n" + extract.MarkerOf(img) + "\n ", "required"},
	} {
		status, b := a.patchChunk(doc.Id, target.Id, map[string]any{"text": tc.text})
		if status != http.StatusUnprocessableEntity || fieldCodes(t, b)["text"] != tc.code {
			t.Errorf("%s: want 422 text %s, got %d %s", name, tc.code, status, b)
		}
	}
	if after := a.chunks(doc.Id); after[i].Text != text {
		t.Errorf("a refused edit changes nothing: %+v", after[i])
	}

	// Removing the marker is allowed.
	if status, b := a.patchChunk(doc.Id, target.Id, map[string]any{"text": "Без картинки."}); status != http.StatusOK {
		t.Errorf("dropping a marker: want 200, got %d %s", status, b)
	}
	if status, _ := a.patchChunk(uuid.New(), target.Id, map[string]any{"enabled": false}); status != http.StatusNotFound {
		t.Errorf("a Chunk under another Document id: want 404, got %d", status)
	}
	if status, _ := a.patchChunk(doc.Id, uuid.New(), map[string]any{"enabled": false}); status != http.StatusNotFound {
		t.Errorf("an unknown Chunk: want 404, got %d", status)
	}
}

func TestChunkEdits_AreRefusedUnlessTheDocumentIsIndexedWhileDisablingItIsNot(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")
	cs := a.chunks(doc.Id)

	release := a.app.OpenAI.HoldEmbeddings()
	defer release()
	enqueueIndex(t, a.app, doc.Id, "running")
	a.waitStatus(doc.Id, "indexing")
	status, b := a.patchChunk(doc.Id, cs[0].Id, map[string]any{"text": "Правка"})
	if status != http.StatusConflict || !strings.Contains(string(b), `"not_indexed"`) {
		t.Errorf("an edit while indexing: want 409 not_indexed, got %d %s", status, b)
	}
	// Disabling goes through, and the vectors the job writes after it are written disabled.
	if got := a.patchDocument(doc.Id, map[string]any{"enabled": false}); got.Status != "indexing" || got.Enabled {
		t.Errorf("a Document disabled while indexing keeps showing indexing: %+v", got)
	}
	release()
	a.waitStatus(doc.Id, "disabled")
	if c := a.chunks(doc.Id)[0]; c.Text != cs[0].Text {
		t.Errorf("the refused edit changed nothing: %+v", c)
	}
	// A disabled Document's Chunks can be edited.
	if status, b := a.patchChunk(doc.Id, cs[0].Id, map[string]any{"enabled": false}); status != http.StatusOK {
		t.Errorf("an edit of a disabled Document: want 200, got %d %s", status, b)
	}

	// Fault injection: a failed Document that still has Chunks, as while a retry is pending.
	conn, err := pgx.Connect(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), `UPDATE documents SET status = 'failed', error = 'planted' WHERE id = $1`, doc.Id); err != nil {
		t.Fatal(err)
	}
	if status, b := a.patchChunk(doc.Id, cs[0].Id, map[string]any{"enabled": true}); status != http.StatusConflict || !strings.Contains(string(b), `"not_indexed"`) {
		t.Errorf("an edit of a failed Document: want 409 not_indexed, got %d %s", status, b)
	}
}

func TestEditingAChunk_RefusesTextOverTheEmbeddingModelsMaxInput(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{"max_input_tokens": 20})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", "Знак 2.1 Главная дорога.").Id, "ready")
	c := a.chunks(doc.Id)[0]
	over, within := strings.TrimSpace(strings.Repeat("слово ", 6)), strings.TrimSpace(strings.Repeat("слово ", 4)) // ~24 and ~16 tokens
	if status, b := a.patchChunk(doc.Id, c.Id, map[string]any{"text": over}); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["text"] != "too_long" {
		t.Errorf("over the Model's max input: want 422 text too_long, got %d %s", status, b)
	}
	if status, b := a.patchChunk(doc.Id, c.Id, map[string]any{"text": within}); status != http.StatusOK {
		t.Errorf("within the Model's max input: want 200, got %d %s", status, b)
	}
}

func TestDeletingADocument_Is204AtOnceThenAJobRemovesItsVectorsOriginalAndImages(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	captions := []string{"3.1 Въезд запрещён"}
	doc := a.waitStatus(a.mustUpload(kb.Id, "a.docx", signsDocx(t, captions, [][]byte{testkit.PNG(t, 2, 2, 51)})).Id, "ready")
	keep := a.waitStatus(a.mustUpload(kb.Id, "b.docx", signsDocx(t, captions, [][]byte{testkit.PNG(t, 2, 2, 52)})).Id, "ready")
	img := markerAfter(t, a.text(doc.Id), captions[0])
	docDir := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String())
	if _, err := os.Stat(filepath.Join(docDir, "original")); err != nil || a.pointCount(kb.Id, doc.Id) == 0 {
		t.Fatalf("want the original and vectors in place first: %v", err)
	}
	keepVectors := a.pointCount(kb.Id, keep.Id)

	a.must(http.StatusNoContent, "DELETE", "/api/documents/"+doc.Id.String(), nil)
	if status, _ := a.call("GET", "/api/documents/"+doc.Id.String(), nil); status != http.StatusNotFound {
		t.Errorf("a deleted Document: want 404, got %d", status)
	}
	if status, _ := a.call("GET", "/api/documents/"+doc.Id.String()+"/chunks", nil); status != http.StatusNotFound {
		t.Errorf("a deleted Document's Chunks: want 404, got %d", status)
	}
	if res, _ := a.image(img, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("an Image of a deleted Document: want 404, got %d", res.StatusCode)
	}
	if ids := listIDs(t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents", nil)); !slices.Equal(ids, []uuid.UUID{keep.Id}) {
		t.Errorf("the list leaves the deleted Document out, got %v", ids)
	}
	testkit.Eventually(t, "the Document's vectors and files are removed", func() bool {
		_, err := os.Stat(docDir)
		return os.IsNotExist(err) && a.pointCount(kb.Id, doc.Id) == 0
	})
	if n := a.pointCount(kb.Id, keep.Id); n != keepVectors {
		t.Errorf("the other Document keeps its %d vectors, got %d", keepVectors, n)
	}
	if _, err := os.Stat(filepath.Join(files, "kb", kb.Id.String(), "docs", keep.Id.String(), "original")); err != nil {
		t.Errorf("the other Document keeps its original: %v", err)
	}
	if status, _ := a.call("DELETE", "/api/documents/"+doc.Id.String(), nil); status != http.StatusNotFound {
		t.Errorf("deleting it again: want 404, got %d", status)
	}
}

func TestDeletingADocumentMidIndexing_LeavesNoVectorsOrFiles(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	release := a.app.OpenAI.HoldEmbeddings()
	defer release()
	doc := a.mustUpload(kb.Id, "a.docx", signsDocx(t, []string{"3.1 Въезд запрещён"}, [][]byte{testkit.PNG(t, 2, 2, 61)}))
	a.waitStatus(doc.Id, "indexing")

	a.must(http.StatusNoContent, "DELETE", "/api/documents/"+doc.Id.String(), nil)
	release()
	docDir := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String())
	testkit.Eventually(t, "nothing of the Document is left", func() bool {
		_, err := os.Stat(docDir)
		return os.IsNotExist(err) && a.pointCount(kb.Id, doc.Id) == 0
	})
}

func TestReconcile_DeletesVectorsWhoseChunkIsGoneAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.createKB(kbBody("Signs", a.embeddingModel(map[string]any{})))
	doc := a.waitStatus(a.addText(kb.Id, "Signs", signs).Id, "ready")
	cs := a.chunks(doc.Id)

	// An orphan: a vector, of a Document that looks alive, with no Chunk row.
	orphan := uuid.New()
	status, b := a.qdrant("PUT", "/collections/kb_"+kb.Id.String()+"/points?wait=true", map[string]any{"points": []any{map[string]any{
		"id": orphan, "vector": testkit.Embed("сирота", kb.VectorSize),
		"payload": map[string]any{"kb_id": kb.Id, "document_id": doc.Id, "chunk_id": orphan, "enabled": true, "held": false, "metadata": map[string]any{}},
	}}})
	if status != http.StatusOK {
		t.Fatalf("planting an orphan: %d %s", status, b)
	}
	if n := a.pointCount(kb.Id, doc.Id); n != len(cs)+1 {
		t.Fatalf("want the orphan planted, got %d vectors", n)
	}

	enqueueJob(t, a.app, jobs.ReconcileVectorsArgs{}, "completed")
	if status, _ := a.qdrant("GET", "/collections/kb_"+kb.Id.String()+"/points/"+orphan.String(), nil); status != http.StatusNotFound {
		t.Errorf("the orphan is deleted, got %d", status)
	}
	if n := a.pointCount(kb.Id, doc.Id); n != len(cs) {
		t.Errorf("every Chunk keeps its vector: want %d, got %d", len(cs), n)
	}
}

func TestDeletingADocumentMidIndexing_LeavesNoFilesEvenWhenTheJobThenFailsAndIsRetried(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	release := a.app.OpenAI.HoldEmbeddings() // the job stops after writing the images
	defer release()
	doc := a.mustUpload(kb.Id, "a.docx", signsDocx(t, []string{"3.1 Въезд запрещён"}, [][]byte{testkit.PNG(t, 2, 2, 71)}))
	docDir := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String())
	testkit.Eventually(t, "the images are written", func() bool {
		entries, _ := os.ReadDir(filepath.Join(docDir, "images"))
		return len(entries) == 1
	})

	a.must(http.StatusNoContent, "DELETE", "/api/documents/"+doc.Id.String(), nil)
	testkit.Eventually(t, "the delete job removes the files", func() bool {
		_, err := os.Stat(docDir)
		return os.IsNotExist(err)
	})
	// What a job that wrote its images just after that removal leaves behind.
	if err := os.MkdirAll(filepath.Join(docDir, "images"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docDir, "images", "late"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}

	a.app.OpenAI.FailEmbeddings(http.StatusServiceUnavailable) // a failure worth a retry, which finds no Document
	release()
	testkit.Eventually(t, "the deleted Document's folder is removed", func() bool {
		_, err := os.Stat(docDir)
		return os.IsNotExist(err)
	})
}
