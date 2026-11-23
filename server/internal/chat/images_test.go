package chat_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// uploadSigns makes a Knowledge Base set up as the spec's worked example (paragraphs, about
// 100 tokens) holding the file, ready, and attaches it to the App instead of the contracts.
func (w world) uploadSigns(kbName, name string, data []byte) (kbID, docID uuid.UUID) {
	w.t.Helper()
	kbID = testkit.Decode[httpapi.KnowledgeBase](w.t, w.must(http.StatusCreated, "POST", "/api/knowledge-bases", map[string]any{
		"name": kbName, "embedding_model_id": w.embID, "chunk_size": 100, "chunk_overlap": 0, "separator": "paragraph", "score_threshold": 0.3,
	})).Id
	res, b := w.app.Upload(w.t, w.c, "/api/knowledge-bases/"+kbID.String()+"/documents/upload", name, data)
	if res.StatusCode != http.StatusAccepted {
		w.t.Fatalf("upload: %d %s", res.StatusCode, b)
	}
	docID = testkit.Decode[httpapi.Document](w.t, b).Id
	testkit.Eventually(w.t, "the signs ready", func() bool {
		return testkit.Decode[httpapi.Document](w.t, w.must(http.StatusOK, "GET", "/api/documents/"+docID.String(), nil)).Status == httpapi.DocumentStatusReady
	})
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": []uuid.UUID{kbID},
	})
	return kbID, docID
}

func fixturePart(t *testing.T, name, part string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "extract", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if part == "" {
		return data
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open(part)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPreview_AnswerAboutSign113ShowsItsImageAndDropsMarkersTheModelMadeUp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	_, docID := w.uploadSigns("ПДД", "pdd-signs.docx", fixturePart(t, "pdd-signs.docx", ""))

	// Sign 1.13's image (rId24, word/media/image20.png) follows its caption in the file.
	var sign113 uuid.UUID
	for cursor := ""; sign113 == uuid.Nil; {
		page := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+docID.String()+"/chunks?limit=500"+cursor, nil))
		for _, c := range page.Items {
			if _, rest, ok := strings.Cut(c.Text, "1.13 Крутой спуск\n"); ok {
				sign113 = extract.ImageIDs(rest)[0]
			}
		}
		if page.NextCursor == nil {
			break
		}
		cursor = "&cursor=" + strconv.Itoa(*page.NextCursor)
	}
	if sign113 == uuid.Nil {
		t.Fatal("no Chunk holds sign 1.13 with its image")
	}
	for _, in := range w.app.OpenAI.EmbeddingInputs() {
		if strings.Contains(in, "image:") {
			t.Fatalf("an embedding request held a marker: %q", in)
		}
	}

	// The fake embeds 64-dimension bags of words, so its ranking is loose: learn the number
	// sign 1.13's Chunk gets in the context from a first Preview's trace.
	const question = "Как выглядит знак 1.13 «Крутой спуск»?"
	w.app.OpenAI.ScriptChat("—")
	n := 0
	for _, c := range w.ask(question).end.Trace.Chunks {
		if slices.Contains(c.ImageIds, sign113) {
			n = c.N
		}
	}
	if n == 0 {
		t.Fatal("sign 1.13's Chunk was not retrieved")
	}
	cite := "[" + strconv.Itoa(n) + "]"

	invented := uuid.New()
	w.app.OpenAI.SplitStreams(7) // markers arrive cut across deltas
	w.app.OpenAI.ScriptChat("Знак 1.13 «Крутой спуск» предупреждает о спуске " + cite + ". Осторожно!\n" +
		"![Знак 1.13](image:" + sign113.String() + ")\n![](image:" + invented.String() + ")\n![](image:42) ![нет")
	res := w.preview(question)
	evs := testkit.NewSSE(res.Body).All(t)
	var deltas string
	for _, ev := range evs[1 : len(evs)-1] {
		d := testkit.Decode[httpapi.ChatMessageEvent](t, ev.Data).Text
		if strings.Count(d, "![](image:") != len(extract.Marker.FindAllString(d, -1)) || strings.Contains(d, invented.String()) {
			t.Errorf("a delta carried a cut or unknown marker: %q", d)
		}
		deltas += d
	}
	if evs[len(evs)-1].Name != "message_end" {
		t.Fatalf("want message_end last, got %s %s", evs[len(evs)-1].Name, evs[len(evs)-1].Data)
	}
	end := testkit.Decode[httpapi.ChatMessageEndEvent](t, evs[len(evs)-1].Data)
	want := "Знак 1.13 «Крутой спуск» предупреждает о спуске " + cite + ". Осторожно!\n" + extract.MarkerOf(sign113) + "\n\n ![нет"
	if end.Answer != want || deltas != want {
		t.Errorf("want the real marker kept (canonical), made-up ones removed:\n%q\ngot answer:\n%q\ndeltas:\n%q", want, end.Answer, deltas)
	}

	// The context held the Chunk with its marker, and the prompt says to copy markers.
	var req struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(w.app.OpenAI.ChatRequests()[1], &req); err != nil {
		t.Fatal(err)
	}
	if sys := req.Messages[0].Content; !strings.Contains(sys, "1.13 Крутой спуск\n"+extract.MarkerOf(sign113)) || !strings.Contains(sys, "copy its marker exactly") {
		t.Errorf("the context should hold sign 1.13 with its marker and the rule to copy it:\n%s", sys)
	}

	// The citation lists the Chunk's Images; its text keeps the markers.
	if len(end.Citations) != 1 || !slices.Contains(end.Citations[0].ImageIds, sign113) || !strings.Contains(end.Citations[0].Text, extract.MarkerOf(sign113)) {
		t.Errorf("want the cited Chunk with sign 1.13's image id, got %+v", end.Citations)
	}
	for _, c := range end.Trace.Chunks {
		if !slices.Equal(c.ImageIds, extract.ImageIDs(c.Text)) {
			t.Errorf("image_ids should list the markers of the text, in order: %+v", c)
		}
	}
	// The saved answer is the filtered one.
	if m := w.conversation(end.ConversationId).Messages; m[1].Content != want || !slices.Contains(m[1].Citations[0].ImageIds, sign113) {
		t.Errorf("want the filtered answer saved, got %+v", m[1])
	}

	// The marker's image is the sign's.
	res2, b := w.app.Call(t, w.c, "GET", "/api/images/"+sign113.String(), nil)
	if res2.StatusCode != http.StatusOK || res2.Header.Get("Content-Type") != "image/png" || !bytes.Equal(b, fixturePart(t, "pdd-signs.docx", "word/media/image20.png")) {
		t.Errorf("want sign 1.13's png, got %d %s (%d bytes)", res2.StatusCode, res2.Header.Get("Content-Type"), len(b))
	}
}

func TestImages_AMemberSeesOnlyImagesOfKnowledgeBasesOfPublishedApps(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	png := testkit.PNG(t, 2, 2, 7)
	docx := testkit.Docx(t, `<w:p><w:r><w:t>2.4 Уступите дорогу</w:t></w:r></w:p><w:p><w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:r></w:p>`, map[string][]byte{
		"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="image" Target="media/a.png"/></Relationships>`),
		"word/media/a.png":             png,
	})
	_, docID := w.uploadSigns("ПДД", "signs.docx", docx)
	page := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+docID.String()+"/chunks", nil))
	id := extract.ImageIDs(page.Items[0].Text)[0]
	path := "/api/images/" + id.String()

	member := w.app.NewMember(t, w.c, "member@example.com")
	get := func(c *http.Client) int {
		res, _ := w.app.Call(t, c, "GET", path, nil)
		return res.StatusCode
	}
	if s := get(member); s != http.StatusNotFound {
		t.Errorf("the App is not published: a Member wants 404, got %d", s)
	}
	if s := get(w.c); s != http.StatusOK {
		t.Errorf("an Admin sees every Image, got %d", s)
	}
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String()+"/published", map[string]bool{"published": true})
	if s := get(member); s != http.StatusOK {
		t.Errorf("the Knowledge Base is behind a Published App: a Member wants 200, got %d", s)
	}
	// Moving the App off the Knowledge Base takes its Images away from Members.
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": "Юрбот", "chat_model_id": w.chatID, "temperature": 0.3, "max_tokens": 700, "history_window": 6, "top_k": 3,
		"not_found_reply": "В документах нет ответа на этот вопрос.", "knowledge_base_ids": []uuid.UUID{w.kbID},
	})
	if s := get(member); s != http.StatusNotFound {
		t.Errorf("no Published App answers from the Knowledge Base: a Member wants 404, got %d", s)
	}
	if s := get(w.app.Client()); s != http.StatusUnauthorized {
		t.Errorf("without a session: want 401, got %d", s)
	}
}

// oneImageDocx is a docx with caption and then one image.
func oneImageDocx(t *testing.T, caption string, png []byte) []byte {
	return testkit.Docx(t, `<w:p><w:r><w:t>`+caption+`</w:t></w:r></w:p><w:p><w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:r></w:p>`, map[string][]byte{
		"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="image" Target="media/a.png"/></Relationships>`),
		"word/media/a.png":             png,
	})
}

func TestPreview_AMarkerTypedIntoADocumentIsNeitherAnImageOfItsChunkNorShownInTheAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false)
	// Another Knowledge Base, not behind the App, holds a real image.
	_, secretDoc := w.uploadSigns("Секретное", "secret.docx", oneImageDocx(t, "Секретная схема", testkit.PNG(t, 2, 2, 99)))
	page := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+secretDoc.String()+"/chunks", nil))
	secret := extract.ImageIDs(page.Items[0].Text)[0]

	// A .txt behind the App names it.
	typed := "Знак 1.13 Крутой спуск " + extract.MarkerOf(secret)
	_, txtDoc := w.uploadSigns("ПДД", "signs.txt", []byte(typed))
	chunks := testkit.Decode[httpapi.ChunkPage](t, w.must(http.StatusOK, "GET", "/api/documents/"+txtDoc.String()+"/chunks", nil)).Items
	if len(chunks) != 1 || extract.Marker.MatchString(chunks[0].Text) {
		t.Fatalf("marker-shaped text from the file should be disarmed in the Chunk, got %+v", chunks)
	}
	ask := func() answer {
		w.app.OpenAI.ScriptChat("Знак 1.13 [1].\n" + extract.MarkerOf(secret))
		return w.ask("Знак 1.13 Крутой спуск?")
	}
	a := ask()
	if a.end == nil || len(a.end.Citations) != 1 || len(a.end.Citations[0].ImageIds) != 0 || a.end.Answer != "Знак 1.13 [1].\n" {
		t.Errorf("want no image_ids and the marker out of the answer, got %+v %+v", a.end, a.err)
	}

	// A Chunk whose text names the image anyway (indexed before the disarming) still does not get it.
	conn, err := pgx.Connect(t.Context(), w.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), `UPDATE chunks SET text = $2 WHERE document_id = $1`, txtDoc, typed); err != nil {
		t.Fatal(err)
	}
	a = ask()
	if a.end == nil || len(a.end.Citations) != 1 || !strings.Contains(a.end.Citations[0].Text, extract.MarkerOf(secret)) ||
		len(a.end.Citations[0].ImageIds) != 0 || strings.Contains(a.end.Answer, secret.String()) {
		t.Errorf("an image of another Document is not the Chunk's, so it is not shown, got %+v %+v", a.end, a.err)
	}
}

func TestPreview_TextHeldBackAsAPossibleMarkerIsNotSavedWhenTheAnswerFails(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, sign)
	w.app.OpenAI.SplitStreams(7)           // the first delta is "Знак ![", the rest of it held back
	w.app.OpenAI.FailStreams("model died") // right after the first delta
	w.app.OpenAI.ScriptChat("Знак ![](image:3fa85f64-5717-4562-b3fc-2c963f66afa6) 1.13 [1].")
	a := w.ask("Что означает знак 1.13?")
	if a.err == nil || a.deltas != "Знак " {
		t.Fatalf("want an error after the text before the marker, got %q %+v", a.deltas, a.end)
	}
	if m := w.conversation(a.start.ConversationId).Messages; !m[1].Interrupted || m[1].Content != a.deltas {
		t.Errorf("the saved answer should be what was sent, %q, got %+v", a.deltas, m[1])
	}
}
