package knowledge_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/testkit"
)

// signsDocx is a docx with a caption and an image per sign, as images holds them in order.
func signsDocx(t *testing.T, captions []string, images [][]byte) []byte {
	t.Helper()
	var body, rels strings.Builder
	parts := map[string][]byte{}
	for i, c := range captions {
		rel := "rId" + string(rune('1'+i))
		body.WriteString(`<w:p><w:r><w:t>` + c + `</w:t></w:r></w:p><w:p><w:r><w:drawing><a:blip r:embed="` + rel + `"/></w:drawing></w:r></w:p>`)
		rels.WriteString(`<Relationship Id="` + rel + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/` + rel + `.png"/>`)
		parts["word/media/"+rel+".png"] = images[i]
	}
	parts["word/_rels/document.xml.rels"] = []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() + `</Relationships>`)
	return testkit.Docx(t, body.String(), parts)
}

// image fetches an Image through the API.
func (c client) image(id uuid.UUID, header http.Header) (*http.Response, []byte) {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.app.URL+"/api/images/"+id.String(), nil)
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return res, b.Bytes()
}

// markerAfter is the id of the marker on the line after caption in text.
func markerAfter(t *testing.T, text, caption string) uuid.UUID {
	t.Helper()
	_, rest, ok := strings.Cut(text, caption+"\n")
	m := extract.Marker.FindStringSubmatchIndex(rest)
	if !ok || m == nil || m[0] != 0 {
		t.Fatalf("no marker right after %q in:\n%s", caption, text)
	}
	return uuid.MustParse(rest[m[2]:m[3]])
}

func TestUpload_DocxImagesAreStoredBesideTheOriginalAndServedAtTheirMarkers(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	sign113, sign114, sign115 := testkit.PNG(t, 3, 2, 113), testkit.PNG(t, 4, 4, 114), testkit.PNG(t, 2, 5, 115)
	captions := []string{"1.13 Крутой спуск", "1.14 Крутой подъём", "1.15 Скользкая дорога"}
	doc := a.waitStatus(a.mustUpload(kb.Id, "signs.docx", signsDocx(t, captions, [][]byte{sign113, sign114, sign115})).Id, "ready")

	// Chunk text keeps the markers where the images were; the embedded text has none.
	text := a.text(doc.Id)
	ids := []uuid.UUID{markerAfter(t, text, captions[0]), markerAfter(t, text, captions[1]), markerAfter(t, text, captions[2])}
	embedded := strings.Join(a.app.OpenAI.EmbeddingInputs(), "\n")
	if strings.Contains(embedded, "image:") || !strings.Contains(embedded, "1.13 Крутой спуск\n1.14 Крутой подъём") {
		t.Errorf("the embedding requests should hold the captions without markers, got:\n%s", embedded)
	}

	// Each image is a file beside the original, and is served after the session check.
	dir := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String())
	for i, png := range [][]byte{sign113, sign114, sign115} {
		if b, err := os.ReadFile(filepath.Join(dir, "images", ids[i].String())); err != nil || !bytes.Equal(b, png) {
			t.Errorf("image %d should be at images/<id> beside the original: %v", i, err)
		}
		res, b := a.image(ids[i], nil)
		h := res.Header
		if res.StatusCode != http.StatusOK || !bytes.Equal(b, png) || h.Get("Content-Type") != "image/png" || h.Get("X-Content-Type-Options") != "nosniff" ||
			h.Get("Cache-Control") != "private, no-cache" || h.Get("Content-Disposition") != "" {
			t.Errorf("image %d: want its bytes inline as image/png, nosniff, revalidated; got %d %v", i, res.StatusCode, h)
		}
		if res, _ := a.image(ids[i], http.Header{"If-None-Match": {h.Get("Etag")}}); res.StatusCode != http.StatusNotModified {
			t.Errorf("image %d: a revalidation should be a 304, got %d", i, res.StatusCode)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "original")); err != nil {
		t.Errorf("the original stays beside its images: %v", err)
	}
	if res, _ := a.app.Call(t, a.app.Client(), "GET", "/api/images/"+ids[0].String(), nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a session: want 401, got %d", res.StatusCode)
	}
	if res, _ := a.image(uuid.New(), nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown id: want 404, got %d", res.StatusCode)
	}

	// Postgres holds each Image's metadata.
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var mime string
	var size int64
	var sum []byte
	var w, h int
	if err := conn.QueryRow(ctx, `SELECT mime, size, sha256, width, height FROM images WHERE id = $1 AND document_id = $2`, ids[0], doc.Id).Scan(&mime, &size, &sum, &w, &h); err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(sign113); mime != "image/png" || size != int64(len(sign113)) || !bytes.Equal(sum, want[:]) || w != 3 || h != 2 {
		t.Errorf("want png, %d bytes, its sha256, 3x2; got %s %d %x %dx%d", len(sign113), mime, size, sum, w, h)
	}
}

func TestIndexJob_ReindexingKeepsMarkersRewritesNoUnchangedImageAndDropsGoneOnes(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	keep, replaced, added := testkit.PNG(t, 3, 3, 1), testkit.PNG(t, 3, 3, 2), testkit.PNG(t, 3, 3, 3)
	captions := []string{"2.1 Главная дорога", "2.2 Конец главной дороги"}
	doc := a.waitStatus(a.mustUpload(kb.Id, "signs.docx", signsDocx(t, captions, [][]byte{keep, replaced})).Id, "ready")
	before := a.text(doc.Id)
	keepID, replacedID := markerAfter(t, before, captions[0]), markerAfter(t, before, captions[1])
	images := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String(), "images")
	stat := func(id uuid.UUID) os.FileInfo {
		t.Helper()
		fi, err := os.Stat(filepath.Join(images, id.String()))
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	keepFile := stat(keepID)

	reindex(t, a.app, doc.Id)
	if after := a.text(doc.Id); after != before {
		t.Errorf("re-indexing the same file should give the same markers:\n%s\n---\n%s", before, after)
	}
	if fi := stat(keepID); !os.SameFile(fi, keepFile) || !fi.ModTime().Equal(keepFile.ModTime()) {
		t.Error("an unchanged image file was rewritten")
	}

	// The original changes under the job: the second sign gets a new image.
	original := filepath.Join(filepath.Dir(images), "original")
	if err := os.WriteFile(original, signsDocx(t, captions, [][]byte{keep, added}), 0o640); err != nil {
		t.Fatal(err)
	}
	reindex(t, a.app, doc.Id)
	after := a.text(doc.Id)
	addedID := markerAfter(t, after, captions[1])
	if markerAfter(t, after, captions[0]) != keepID || addedID == replacedID {
		t.Errorf("the kept image keeps its marker and the new one gets its own:\n%s", after)
	}
	if fi := stat(keepID); !os.SameFile(fi, keepFile) || !fi.ModTime().Equal(keepFile.ModTime()) {
		t.Error("an unchanged image file was rewritten")
	}
	if _, err := os.Stat(filepath.Join(images, replacedID.String())); !os.IsNotExist(err) {
		t.Errorf("the image no longer in the file should be removed, stat: %v", err)
	}
	if res, _ := a.image(replacedID, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("the gone image: want 404, got %d", res.StatusCode)
	}
	if res, b := a.image(addedID, nil); res.StatusCode != http.StatusOK || !bytes.Equal(b, added) {
		t.Errorf("the new image: want it served, got %d", res.StatusCode)
	}
}

func TestDeleting_ImagesGoWithTheirDocumentAndKnowledgeBase(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	captions := []string{"3.1 Въезд запрещён", "3.2 Движение запрещено"}
	first := a.waitStatus(a.mustUpload(kb.Id, "a.docx", signsDocx(t, captions, [][]byte{testkit.PNG(t, 2, 2, 31), testkit.PNG(t, 2, 2, 32)})).Id, "ready")
	second := a.waitStatus(a.mustUpload(kb.Id, "b.docx", signsDocx(t, captions[:1], [][]byte{testkit.PNG(t, 2, 2, 33)})).Id, "ready")
	firstImage, secondImage := markerAfter(t, a.text(first.Id), captions[0]), markerAfter(t, a.text(second.Id), captions[0])

	// A Document's row going takes its Images' rows along (ticket 16 adds the endpoint and the files).
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `DELETE FROM documents WHERE id = $1`, first.Id); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM images WHERE document_id = $1`, first.Id).Scan(&left); err != nil || left != 0 {
		t.Errorf("want the Document's Image rows gone with it, %d left (%v)", left, err)
	}
	if res, _ := a.image(firstImage, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("an Image of a deleted Document: want 404, got %d", res.StatusCode)
	}

	// Deleting the Knowledge Base removes the rest, files included.
	a.must(http.StatusNoContent, "DELETE", "/api/knowledge-bases/"+kb.Id.String(), nil)
	if res, _ := a.image(secondImage, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("an Image of a deleted Knowledge Base: want 404, got %d", res.StatusCode)
	}
	testkit.Eventually(t, "the Knowledge Base's files, images included, are removed", func() bool {
		_, err := os.Stat(filepath.Join(files, "kb", kb.Id.String()))
		return os.IsNotExist(err)
	})
}

func TestIndexJob_ADocumentThatFailsForGoodKeepsNoImagesAndOnlyReadyOnesAreServed(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	captions := []string{"4.1.1 Движение прямо"}
	doc := a.waitStatus(a.mustUpload(kb.Id, "signs.docx", signsDocx(t, captions, [][]byte{testkit.PNG(t, 2, 2, 41)})).Id, "ready")
	id := markerAfter(t, a.text(doc.Id), captions[0])
	docDir := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String())

	// Only a ready Document's Images are served.
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	setStatus := func(status string) {
		if _, err := conn.Exec(ctx, `UPDATE documents SET status = $2 WHERE id = $1`, doc.Id, status); err != nil {
			t.Fatal(err)
		}
	}
	setStatus("indexing")
	if res, _ := a.image(id, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("an Image of a Document being indexed: want 404, got %d", res.StatusCode)
	}
	setStatus("ready")

	// The original turns unreadable: the re-index fails for good and takes the Images along.
	if err := os.WriteFile(filepath.Join(docDir, "original"), []byte("not a zip"), 0o640); err != nil {
		t.Fatal(err)
	}
	enqueueIndex(t, a.app, doc.Id, "cancelled")
	a.waitStatus(doc.Id, "failed")
	if _, err := os.Stat(filepath.Join(docDir, "images")); !os.IsNotExist(err) {
		t.Errorf("a failed Document's image files should be removed, stat: %v", err)
	}
	var rows int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM images WHERE document_id = $1`, doc.Id).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("a failed Document's Image rows should be removed, %d left (%v)", rows, err)
	}

	// A Document without images gets no images folder.
	plain := a.waitStatus(a.mustUpload(kb.Id, "plain.docx", testkit.Docx(t, `<w:p><w:r><w:t>Без картинок</w:t></w:r></w:p>`)).Id, "ready")
	if _, err := os.Stat(filepath.Join(files, "kb", kb.Id.String(), "docs", plain.Id.String(), "images")); !os.IsNotExist(err) {
		t.Errorf("want no images folder for a Document without images, stat: %v", err)
	}
}

func TestIndexJob_AKnowledgeBaseDeletedMidIndexingLeavesNoImageFiles(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	a := newAdmin(t, "FILES_PATH="+files)
	body := kbBody("Signs", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 100
	kb := a.createKB(body)
	release := a.app.OpenAI.HoldEmbeddings() // the job stops after writing the images, before the rows
	defer release()
	doc := a.mustUpload(kb.Id, "signs.docx", signsDocx(t, []string{"5.1 Автомагистраль"}, [][]byte{testkit.PNG(t, 2, 2, 51)}))
	docDir := filepath.Join(files, "kb", kb.Id.String(), "docs", doc.Id.String())
	testkit.Eventually(t, "the images are written", func() bool {
		entries, _ := os.ReadDir(filepath.Join(docDir, "images"))
		return len(entries) == 1
	})

	a.must(http.StatusNoContent, "DELETE", "/api/knowledge-bases/"+kb.Id.String(), nil)
	testkit.Eventually(t, "the Knowledge Base's files are removed", func() bool {
		_, err := os.Stat(filepath.Join(files, "kb", kb.Id.String()))
		return os.IsNotExist(err)
	})
	// What a job that wrote its images just after that removal leaves behind.
	if err := os.MkdirAll(filepath.Join(docDir, "images"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docDir, "images", "late"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}

	release()
	testkit.Eventually(t, "the deleted Document's folder is removed once its rows cannot be stored", func() bool {
		_, err := os.Stat(docDir)
		return os.IsNotExist(err)
	})
}

func TestUpload_PDFImageIsStoredAndServedAtItsMarker(t *testing.T) {
	t.Parallel()
	testkit.NeedPdftotext(t)
	a := newAdmin(t)
	kb := a.createKB(kbBody("PDF signs", a.embeddingModel(map[string]any{})))
	pdf := testkit.PDFPages(t, testkit.PDFPage{Text: "Sign 1.13 Steep descent",
		Images: []testkit.PDFImage{{W: 60, H: 60, RGB: [3]byte{200, 0, 0}, X: 72, Y: 300, DW: 120, DH: 120}}})
	doc := a.waitStatus(a.mustUpload(kb.Id, "signs.pdf", pdf).Id, "ready")

	id := markerAfter(t, a.text(doc.Id), "Sign 1.13 Steep descent\n")
	res, b := a.image(id, nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("want the PDF's image served as png, got %d %v", res.StatusCode, res.Header)
	}
	if sum := sha256.Sum256(b); uuid.NewSHA1(uuid.Nil, sum[:]) != id {
		t.Errorf("the served bytes should be the Image its id was derived from")
	}
}
