package knowledge_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

func (c client) upload(kbID uuid.UUID, name string, data []byte) (int, []byte) {
	c.t.Helper()
	res, b := c.app.Upload(c.t, c.c, "/api/knowledge-bases/"+kbID.String()+"/documents/upload", name, data)
	return res.StatusCode, b
}

func (c client) mustUpload(kbID uuid.UUID, name string, data []byte) httpapi.Document {
	c.t.Helper()
	status, b := c.upload(kbID, name, data)
	if status != http.StatusAccepted {
		c.t.Fatalf("upload %s: want 202, got %d %s", name, status, b)
	}
	return testkit.Decode[httpapi.Document](c.t, b)
}

// download fetches a Document's original, with header set on the request.
func (c client) download(id uuid.UUID, header http.Header) (*http.Response, []byte) {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.app.URL+"/api/documents/"+id.String()+"/file", nil)
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func extractFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "extract", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (c client) text(docID uuid.UUID) string {
	c.t.Helper()
	var parts []string
	for _, ch := range c.chunks(docID) {
		parts = append(parts, ch.Text)
	}
	return strings.Join(parts, "\n")
}

func TestUpload_EachFormatIsExtractedIndexedAndItsOriginalIsDownloadable(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	body := kbBody("Files", a.embeddingModel(map[string]any{}))
	body["chunk_size"] = 400
	kb := a.createKB(body)

	cases := []struct {
		file    string
		has     []string
		hasNot  []string
		chunked bool
	}{
		{"notes.md", []string{"Стоянка запрещена ближе 5 м от перекрёстка."}, nil, false},
		{"page.html", []string{"Знак 1.1 «Железнодорожный переезд со шлагбаумом»."}, []string{"<p>", "notText"}, false},
		{"fines.csv", []string{"Статья: 1; Нарушение: Превышение скорости; Штраф: 5 МРП"}, nil, false},
		{"regulation.txt", []string{"Работник имеет право на отпуск."}, []string{"Страница 1 из 4"}, false},
		{"pdd-signs.docx", []string{"1.4.1 Приближение к железнодорожному переезду", "1.10 Выезд на набережную"}, []string{"ĸ"}, true},
	}
	docs := map[string]httpapi.Document{}
	for _, c := range cases {
		data := extractFixture(t, c.file)
		d := a.mustUpload(kb.Id, c.file, data)
		sum := sha256.Sum256(data)
		if d.Status != "queued" || d.Title != c.file || d.FileName == nil || *d.FileName != c.file || d.FileSize == nil || *d.FileSize != int64(len(data)) ||
			d.ContentHash != hex.EncodeToString(sum[:]) || d.KnowledgeBaseId != kb.Id {
			t.Errorf("%s: an uploaded Document is queued with its file's name, size and bytes hash: %+v", c.file, d)
		}
		docs[c.file] = d
	}
	for _, c := range cases {
		d := a.waitStatus(docs[c.file].Id, "ready")
		text := a.text(d.Id)
		for _, s := range c.has {
			if !strings.Contains(text, s) {
				t.Errorf("%s: the Chunks should hold %q", c.file, s)
			}
		}
		for _, s := range c.hasNot {
			if strings.Contains(text, s) {
				t.Errorf("%s: the Chunks should not hold %q", c.file, s)
			}
		}
		if c.chunked && d.ChunkCount < 10 {
			t.Errorf("%s: want many Chunks, got %d", c.file, d.ChunkCount)
		}

		res, b := a.download(d.Id, nil)
		if res.StatusCode != http.StatusOK || !bytes.Equal(b, extractFixture(t, c.file)) {
			t.Errorf("%s: download: want the original bytes, got %d (%d bytes)", c.file, res.StatusCode, len(b))
		}
		if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, c.file) {
			t.Errorf("%s: served as an attachment named after the file, got %q", c.file, cd)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: never sniffed", c.file)
		}
	}

	docx := docs["pdd-signs.docx"].Id
	res, b := a.download(docx, http.Header{"Range": {"bytes=0-3"}})
	if res.StatusCode != http.StatusPartialContent || string(b) != "PK\x03\x04" {
		t.Errorf("a Range request gets 206 and those bytes, got %d %q", res.StatusCode, b)
	}

	text := a.addText(kb.Id, "Raw", "raw text")
	if res, b := a.download(text.Id, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("a raw-text Document has no original: want 404, got %d %s", res.StatusCode, b)
	}
	if got := a.document(text.Id); got.FileName != nil || got.FileSize != nil {
		t.Errorf("a raw-text Document has no file_name or file_size: %+v", got)
	}
	member := client{t, a.app, a.app.NewMember(t, a.c, "member@example.com")}
	if res, _ := member.download(docx, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("a Member cannot download originals: want 403, got %d", res.StatusCode)
	}
	if status, _ := member.upload(kb.Id, "m.txt", []byte("member upload")); status != http.StatusForbidden {
		t.Errorf("a Member cannot upload: want 403, got %d", status)
	}
}

func TestUpload_TheSameBytesTwiceInAKnowledgeBaseIs409WithTheExistingID(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	model := a.embeddingModel(map[string]any{})
	kb := a.createKB(kbBody("One", model))
	other := a.createKB(kbBody("Two", model))
	data := []byte("Знак 2.1 «Главная дорога».")

	first := a.mustUpload(kb.Id, "main-road.txt", data)
	duplicate := func(status int, b []byte, what string) {
		t.Helper()
		e := testkit.Decode[httpapi.Error](t, b)
		if status != http.StatusConflict || e.Error.Code != "duplicate" || e.Error.ExistingId == nil || *e.Error.ExistingId != first.Id {
			t.Errorf("%s: want 409 duplicate with existing_id %s, got %d %s", what, first.Id, status, b)
		}
	}
	status, b := a.upload(kb.Id, "renamed.md", data)
	duplicate(status, b, "the same bytes under another name")
	status, b = a.call("POST", "/api/knowledge-bases/"+kb.Id.String()+"/documents", map[string]any{"title": "Same", "text": string(data)})
	duplicate(status, b, "a raw text equal to an uploaded file's bytes")
	a.mustUpload(other.Id, "main-road.txt", data) // another Knowledge Base is another scope

	// Concurrent uploads of one new file: the unique index lets exactly one through.
	race := []byte("Знак 2.4 «Уступите дорогу».")
	var (
		mu       sync.Mutex
		statuses = map[int]int{}
		ids      = map[uuid.UUID]bool{}
		wg       sync.WaitGroup
	)
	for range 8 {
		wg.Go(func() {
			status, b := a.upload(kb.Id, "yield.txt", race)
			mu.Lock()
			defer mu.Unlock()
			statuses[status]++
			if status == http.StatusAccepted {
				ids[testkit.Decode[httpapi.Document](t, b).Id] = true
			} else if e := testkit.Decode[httpapi.Error](t, b); e.Error.ExistingId != nil {
				ids[*e.Error.ExistingId] = true
			}
		})
	}
	wg.Wait()
	if statuses[http.StatusAccepted] != 1 || statuses[http.StatusConflict] != 7 || len(ids) != 1 {
		t.Errorf("want one 202 and seven 409 naming its id, got %v with ids %v", statuses, ids)
	}
	page := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents", nil))
	if len(page.Items) != 2 {
		t.Errorf("want 2 Documents in the Knowledge Base, got %+v", page.Items)
	}
}

func TestUpload_RefusesFilesOverTheLimitUnsupportedOrEmpty(t *testing.T) {
	t.Parallel()
	a := newAdmin(t, "MAX_UPLOAD_BYTES=1024")
	kb := a.createKB(kbBody("Small", a.embeddingModel(map[string]any{})))

	a.mustUpload(kb.Id, "exact.txt", bytes.Repeat([]byte("a"), 1024))
	for _, size := range []int{1025, 3 << 20} {
		status, b := a.upload(kb.Id, "big.txt", bytes.Repeat([]byte("b"), size))
		if e := testkit.Decode[httpapi.Error](t, b); status != http.StatusRequestEntityTooLarge || e.Error.Code != "payload_too_large" || !strings.Contains(e.Error.Message, "1024") {
			t.Errorf("%d bytes: want 413 payload_too_large naming the limit, got %d %s", size, status, b)
		}
	}

	for name, want := range map[string]string{"old.doc": "unsupported_file_type", "empty.txt": "required"} {
		data := []byte("\xD0\xCF\x11\xE0")
		if name == "empty.txt" {
			data = nil
		}
		if status, b := a.upload(kb.Id, name, data); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["file"] != want {
			t.Errorf("%s: want 422 file %s, got %d %s", name, want, status, b)
		}
	}
	if status, _ := a.upload(uuid.New(), "a.txt", []byte("x")); status != http.StatusNotFound {
		t.Errorf("unknown Knowledge Base: want 404, got %d", status)
	}
	res, b := a.app.Call(t, a.c, "POST", "/api/knowledge-bases/"+kb.Id.String()+"/documents/upload", map[string]any{"text": "json"})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("a JSON body is not multipart: want 400, got %d %s", res.StatusCode, b)
	}

	page := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents", nil))
	if len(page.Items) != 1 || page.Items[0].Title != "exact.txt" {
		t.Errorf("only the file within the limit is a Document: %+v", page.Items)
	}
}

func TestUpload_DocxUnpackingPastTheLimitFailsWithTheReason(t *testing.T) {
	t.Parallel()
	a := newAdmin(t, "MAX_UNZIPPED_BYTES=1048576")
	kb := a.createKB(kbBody("Bombs", a.embeddingModel(map[string]any{})))
	bomb := testkit.Docx(t, `<w:p><w:r><w:t>`+strings.Repeat("a", 2<<20)+`</w:t></w:r></w:p>`)

	d := a.waitStatus(a.mustUpload(kb.Id, "bomb.docx", bomb).Id, "failed")
	if d.Error == nil || !strings.Contains(*d.Error, "unpacks to more than 1048576 bytes") || d.ChunkCount != 0 {
		t.Errorf("want failed with the zip-bomb reason and no Chunks, got %+v (error %v)", d, d.Error)
	}
	if res, b := a.download(d.Id, nil); res.StatusCode != http.StatusOK || !bytes.Equal(b, bomb) {
		t.Errorf("the original of a failed Document stays downloadable, got %d", res.StatusCode)
	}

	again := a.mustUpload(kb.Id, "bomb.docx", bomb) // a failed Document does not block uploading the file again
	a.waitStatus(again.Id, "failed")
	if again.Id == d.Id {
		t.Errorf("want a new Document, got the failed one")
	}

	ok := a.waitStatus(a.mustUpload(kb.Id, "fine.docx", testkit.Docx(t, `<w:p><w:r><w:t>Знак 2.1</w:t></w:r></w:p>`)).Id, "ready")
	if got := a.text(ok.Id); got != "Знак 2.1" {
		t.Errorf("a docx within the limit is indexed, got %q", got)
	}
}

func TestUpload_PDFIsIndexedAndAScanFailsSayingOCRIsNotSupported(t *testing.T) {
	t.Parallel()
	testkit.NeedPdftotext(t)
	a := newAdmin(t)
	kb := a.createKB(kbBody("PDFs", a.embeddingModel(map[string]any{})))

	text := extractFixture(t, "regulation.pdf")
	d := a.waitStatus(a.mustUpload(kb.Id, "regulation.pdf", text).Id, "ready")
	if got := a.text(d.Id); !strings.Contains(got, "Работник имеет право на отпуск.") || strings.Contains(got, "Ромашка") || strings.Contains(got, "Страница") {
		t.Errorf("want the PDF's text without its repeated header and footer, got %q", got)
	}
	if res, b := a.download(d.Id, nil); res.StatusCode != http.StatusOK || !bytes.Equal(b, text) {
		t.Errorf("the original PDF is downloadable, got %d", res.StatusCode)
	}

	scan := a.waitStatus(a.mustUpload(kb.Id, "scan.pdf", extractFixture(t, "scan.pdf")).Id, "failed")
	if scan.Error == nil || !strings.Contains(*scan.Error, "OCR is not supported") || scan.ChunkCount != 0 {
		t.Errorf("want failed saying OCR is not supported, got %+v (error %v)", scan, scan.Error)
	}
}

func TestUpload_HungPdftotextFailsTheDocumentAndTheWorkerGoesOn(t *testing.T) {
	t.Parallel()
	a := newAdmin(t, "PDFTOTEXT_TIMEOUT=300ms", "PATH="+testkit.FakePdftotext(t, "exec sleep 60"))
	kb := a.createKB(kbBody("Hung", a.embeddingModel(map[string]any{})))

	d := a.waitStatus(a.mustUpload(kb.Id, "hung.pdf", extractFixture(t, "rules.pdf")).Id, "failed")
	if d.Error == nil || !strings.Contains(*d.Error, "did not finish within 300ms") {
		t.Errorf("want failed with the timeout reason, got %+v (error %v)", d, d.Error)
	}
	a.waitStatus(a.mustUpload(kb.Id, "after.txt", []byte("Знак 2.1")).Id, "ready")
}
