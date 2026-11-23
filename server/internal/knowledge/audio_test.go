package knowledge_test

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/testkit"
)

// speechModel registers the fake server's speech-to-text Model under a provider of its own
// and returns its id. maxFileSize 0 keeps the default limit.
func (c client) speechModel(maxFileSize int64) uuid.UUID {
	c.t.Helper()
	p := testkit.Decode[httpapi.Provider](c.t, c.must(http.StatusCreated, "POST", "/api/providers", map[string]any{"name": "Whisper", "base_url": c.app.OpenAI.URL}))
	body := map[string]any{"name": "fake-whisper", "type": "speech-to-text"}
	if maxFileSize > 0 {
		body["max_file_size_bytes"] = maxFileSize
	}
	return testkit.Decode[httpapi.Model](c.t, c.must(http.StatusCreated, "POST", "/api/providers/"+p.Id.String()+"/models", body)).Id
}

// audioKB creates a Knowledge Base that transcribes audio with a speech-to-text Model
// limited to maxFileSize bytes (0: the default).
func (c client) audioKB(maxFileSize int64) httpapi.KnowledgeBase {
	c.t.Helper()
	body := kbBody("Recordings", c.embeddingModel(map[string]any{}))
	body["chunk_size"] = 400
	body["speech_to_text_model_id"] = c.speechModel(maxFileSize)
	return c.createKB(body)
}

func TestAudio_IsTranscribedThenItsTranscriptIsChunkedAndEmbeddedAndTheOriginalKept(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(0)
	if kb.SpeechToTextModelId == nil {
		t.Fatalf("the Knowledge Base shows its speech-to-text Model: %+v", kb)
	}
	// Latin ĸ inside a Cyrillic word and a full-width digit, as a model may emit them.
	a.app.OpenAI.SetTranscript("Штраф за превышение сĸорости составляет ５ МРП.")

	docs := map[string]httpapi.Document{}
	for _, name := range []string{"lecture.mp3", "call.wav", "memo.m4a", "talk.ogg", "voice.webm"} {
		d := a.mustUpload(kb.Id, name, []byte("audio of "+name))
		if d.Status != "queued" || d.FileName == nil || *d.FileName != name || d.FileSize == nil || *d.FileSize != int64(len("audio of "+name)) {
			t.Errorf("%s: an uploaded recording is a queued Document with its file's name and size: %+v", name, d)
		}
		docs[name] = d
	}
	for name, d := range docs {
		d = a.waitStatus(d.Id, "ready")
		if got := a.text(d.Id); got != "Штраф за превышение скорости составляет 5 МРП." {
			t.Errorf("%s: the Chunks hold the normalized Transcript, got %q", name, got)
		}
		if n := a.pointCount(kb.Id, d.Id); d.ChunkCount == 0 || n != d.ChunkCount {
			t.Errorf("%s: every Chunk of the Transcript is embedded: %d Chunks, %d vectors", name, d.ChunkCount, n)
		}
		if res, b := a.download(d.Id, nil); res.StatusCode != http.StatusOK || string(b) != "audio of "+name {
			t.Errorf("%s: the original audio is downloadable, got %d %q", name, res.StatusCode, b)
		}
	}

	sent := map[string]testkit.Transcription{} // by the bytes sent
	for _, tr := range a.app.OpenAI.Transcriptions() {
		if tr.Model != "fake-whisper" {
			t.Errorf("transcribed with the Knowledge Base's speech-to-text Model, got %q", tr.Model)
		}
		sent[string(tr.Audio)] = tr
	}
	for name := range docs {
		tr, ok := sent["audio of "+name]
		if ext := filepath.Ext(name); !ok || tr.Filename != "audio"+ext || !strings.HasPrefix(tr.ContentType, "audio/") {
			t.Errorf("%s: the original bytes go to the transcription endpoint as audio%s with an audio type, got %+v", name, ext, tr)
		}
	}
	if len(a.app.OpenAI.Transcriptions()) != len(docs) {
		t.Errorf("one transcription per recording, got %d", len(a.app.OpenAI.Transcriptions()))
	}
}

func TestAudio_NeedsASpeechToTextModelOnTheKnowledgeBase(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	embedding := a.embeddingModel(map[string]any{})
	kb := a.createKB(kbBody("Text only", embedding))
	if kb.SpeechToTextModelId != nil {
		t.Errorf("a Knowledge Base has no speech-to-text Model unless one is set: %+v", kb)
	}
	if status, b := a.upload(kb.Id, "lecture.mp3", []byte("audio")); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["file"] != "speech_to_text_model_required" {
		t.Errorf("audio without a speech-to-text Model: want 422 file speech_to_text_model_required, got %d %s", status, b)
	}

	put := func(sttID any) (int, []byte) {
		body := kbBody("Text only", embedding)
		delete(body, "embedding_model_id")
		if sttID != nil {
			body["speech_to_text_model_id"] = sttID
		}
		return a.call("PUT", "/api/knowledge-bases/"+kb.Id.String(), body)
	}
	for _, c := range []struct {
		id   any
		code string
	}{{embedding, "not_applicable"}, {uuid.New(), "invalid_option"}} {
		if status, b := put(c.id); status != http.StatusUnprocessableEntity || fieldCodes(t, b)["speech_to_text_model_id"] != c.code {
			t.Errorf("speech_to_text_model_id %v: want 422 %s, got %d %s", c.id, c.code, status, b)
		}
	}
	stt := a.speechModel(0)
	if status, b := put(stt); status != http.StatusOK || testkit.Decode[httpapi.KnowledgeBase](t, b).SpeechToTextModelId == nil {
		t.Fatalf("setting a speech-to-text Model: want 200 with it, got %d %s", status, b)
	}
	a.waitStatus(a.mustUpload(kb.Id, "lecture.mp3", []byte("audio")).Id, "ready")

	status, b := a.call("DELETE", "/api/models/"+stt.String(), nil)
	if e := testkit.Decode[httpapi.Error](t, b); status != http.StatusConflict || e.Error.Code != "in_use" || e.Error.UsedBy == nil ||
		len(*e.Error.UsedBy) != 1 || (*e.Error.UsedBy)[0].Id != kb.Id || (*e.Error.UsedBy)[0].Kind != "knowledge_base" {
		t.Errorf("deleting a speech-to-text Model a Knowledge Base uses: want 409 in_use naming it, got %d %s", status, b)
	}
	a.must(http.StatusOK, "PUT", "/api/models/"+stt.String(), map[string]any{"name": "whisper-1"}) // not indexed with, so renaming is fine

	if status, b := put(nil); status != http.StatusOK || testkit.Decode[httpapi.KnowledgeBase](t, b).SpeechToTextModelId != nil {
		t.Errorf("a PUT without speech_to_text_model_id clears it, got %d %s", status, b)
	}
	a.must(http.StatusNoContent, "DELETE", "/api/models/"+stt.String(), nil)
}

func TestAudio_OverTheModelsMaxFileSizeIs413AndNeverSent(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(1024)

	ok := a.mustUpload(kb.Id, "exact.mp3", bytes.Repeat([]byte("a"), 1024))
	status, b := a.upload(kb.Id, "long.mp3", bytes.Repeat([]byte("b"), 1025))
	if e := testkit.Decode[httpapi.Error](t, b); status != http.StatusRequestEntityTooLarge || e.Error.Code != "audio_too_large" ||
		!strings.Contains(e.Error.Message, "1024") || !strings.Contains(e.Error.Message, "never split") {
		t.Errorf("audio one byte over the limit: want 413 audio_too_large naming the limit, got %d %s", status, b)
	}
	a.waitStatus(ok.Id, "ready")

	if got := a.app.OpenAI.Transcriptions(); len(got) != 1 || len(got[0].Audio) != 1024 {
		t.Errorf("only the audio within the limit is transcribed, got %+v", got)
	}
	page := testkit.Decode[httpapi.DocumentPage](t, a.must(http.StatusOK, "GET", "/api/knowledge-bases/"+kb.Id.String()+"/documents", nil))
	if len(page.Items) != 1 {
		t.Errorf("only the audio within the limit is a Document: %+v", page.Items)
	}
}

func TestAudio_ATranscriptionTheProviderRefusesFailsWithItsReason(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(0)
	a.app.OpenAI.FailTranscriptions(http.StatusBadRequest, "Invalid file format. Supported formats: flac, mp3, wav")

	d := a.waitStatus(a.mustUpload(kb.Id, "broken.mp3", []byte("not really audio")).Id, "failed")
	if d.Error == nil || !strings.Contains(*d.Error, "fake-whisper") || !strings.Contains(*d.Error, "Invalid file format") || d.ChunkCount != 0 {
		t.Errorf("want failed naming the Model and the provider's reason, with no Chunks, got %+v (error %v)", d, d.Error)
	}
	if res, b := a.download(d.Id, nil); res.StatusCode != http.StatusOK || string(b) != "not really audio" {
		t.Errorf("the original of a failed recording stays downloadable, got %d", res.StatusCode)
	}
}

func TestAudio_AStalledTranscriptionIsStoppedByTheJobTimeoutAndTheWorkerGoesOn(t *testing.T) {
	t.Parallel()
	a := newAdmin(t, "TRANSCRIBE_TIMEOUT=2s")
	kb := a.audioKB(0)
	abandoned := a.app.OpenAI.Stall("/v1/audio/transcriptions")

	d := a.mustUpload(kb.Id, "endless.mp3", []byte("audio that never ends"))
	a.waitStatus(d.Id, "transcribing")
	d = a.waitStatus(d.Id, "failed")
	if d.Error == nil || !strings.Contains(*d.Error, "did not finish in time") {
		t.Errorf("want failed with the timeout reason, got %+v (error %v)", d, d.Error)
	}
	select {
	case <-abandoned:
	case <-time.After(5 * time.Second):
		t.Error("the upstream transcription request was not cancelled")
	}
	a.waitStatus(a.mustUpload(kb.Id, "after.txt", []byte("Знак 2.1")).Id, "ready")
}

func TestAudio_ATranscribeJobRunAgainAfterSuccessDoesNotTranscribeAgain(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(0)
	d := a.waitStatus(a.mustUpload(kb.Id, "lecture.mp3", []byte("audio")).Id, "ready")

	enqueueJob(t, a.app, knowledge.TranscribeDocumentArgs{DocumentID: d.Id}, "completed") // a re-run, or River's rescue
	if got := a.app.OpenAI.Transcriptions(); len(got) != 1 {
		t.Errorf("a finished Document is not transcribed again, got %d transcriptions", len(got))
	}
	if got := a.document(d.Id); got.Status != "ready" || got.ChunkCount != d.ChunkCount {
		t.Errorf("the Document stays ready with its Chunks: %+v", got)
	}

	// Fault injection: the window after the Transcript is stored, when the Document waits
	// queued for its index job, and the transcribe job runs again.
	pool, err := pgxpool.New(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(context.Background(), `UPDATE documents SET status = 'queued' WHERE id = $1`, d.Id); err != nil {
		t.Fatal(err)
	}
	enqueueJob(t, a.app, knowledge.TranscribeDocumentArgs{DocumentID: d.Id}, "completed")
	if got := a.app.OpenAI.Transcriptions(); len(got) != 1 {
		t.Errorf("a Document waiting to be indexed is not transcribed again, got %d transcriptions", len(got))
	}
	if got := a.document(d.Id); got.Status != "queued" {
		t.Errorf("the re-run leaves the Document to its index job, got %s", got.Status)
	}
}

func TestRestart_AnInterruptedTranscriptionFailsSayingSo(t *testing.T) {
	t.Parallel()
	a := newAdmin(t)
	kb := a.audioKB(0)
	orphan := a.waitStatus(a.mustUpload(kb.Id, "lecture.mp3", []byte("audio")).Id, "ready")
	// Fault injection: the process died mid-transcription on the last attempt, so no job is left.
	pool, err := pgxpool.New(context.Background(), a.app.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(context.Background(), `UPDATE documents SET status = 'transcribing' WHERE id = $1`, orphan.Id); err != nil {
		t.Fatal(err)
	}
	a.app = a.app.Restart(t) // the sweep runs on start

	if got := a.waitStatus(orphan.Id, "failed"); got.Error == nil || *got.Error != knowledge.InterruptedTranscriptionReason {
		t.Errorf("want the orphan failed as an interrupted transcription: %+v (error %v)", got, got.Error)
	}
}
