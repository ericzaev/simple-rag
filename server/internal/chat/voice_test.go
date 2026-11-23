package chat_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"rag-assistant/server/internal/httpapi"
	"rag-assistant/server/internal/testkit"
)

// Recordings as MediaRecorder starts them: Chrome's WebM (EBML header) and Safari's MP4
// (an ftyp box), each followed by stand-in frames.
var (
	webmRecording = []byte("\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01\x42\xf7\x81\x01\x42\xf2\x81\x04\x42\xf3\x81\x08\x42\x82\x84webm opus frames")
	mp4Recording  = []byte("\x00\x00\x00\x1cftypiso5\x00\x00\x02\x00iso5iso6mp41\x00\x00\x00\x08moov aac frames")
	// longRecording is well past the 256 KiB net/http reads of a body it is answered early on.
	longRecording = append(append([]byte{}, webmRecording...), bytes.Repeat([]byte{0}, 4<<20)...)
)

// setVoice turns the App's voice input on with a new speech-to-text Model limited to
// maxFileSize bytes (0: the default) and returns the Model's id, or turns it off when off.
func (w world) setVoice(off bool, maxFileSize int64) uuid.UUID {
	w.t.Helper()
	return w.setVoiceAt(off, maxFileSize, w.app.OpenAI.URL)
}

// setVoiceAt is setVoice with the speech-to-text Model's provider at baseURL.
func (w world) setVoiceAt(off bool, maxFileSize int64, baseURL string) uuid.UUID {
	w.t.Helper()
	var stt *uuid.UUID
	if !off {
		p := testkit.Decode[httpapi.Provider](w.t, w.must(http.StatusCreated, "POST", "/api/providers", map[string]any{"name": "Whisper " + uuid.NewString(), "base_url": baseURL}))
		body := map[string]any{"name": "fake-whisper", "type": "speech-to-text"}
		if maxFileSize > 0 {
			body["max_file_size_bytes"] = maxFileSize
		}
		id := testkit.Decode[httpapi.Model](w.t, w.must(http.StatusCreated, "POST", "/api/providers/"+p.Id.String()+"/models", body)).Id
		stt = &id
	}
	a := testkit.Decode[httpapi.App](w.t, w.must(http.StatusOK, "GET", "/api/apps/"+w.appID.String(), nil))
	w.must(http.StatusOK, "PUT", "/api/apps/"+w.appID.String(), map[string]any{
		"name": a.Name, "system_prompt": a.SystemPrompt, "chat_model_id": a.ChatModelId, "temperature": a.Temperature,
		"max_tokens": a.MaxTokens, "history_window": a.HistoryWindow, "top_k": a.TopK, "not_found_reply": a.NotFoundReply,
		"knowledge_base_ids": a.KnowledgeBaseIds, "speech_to_text_model_id": stt,
	})
	if stt == nil {
		return uuid.Nil
	}
	return *stt
}

// transcribe sends a recording as a browser sends a Blob: a part named file, filename
// "blob", no audio type.
func (w world) transcribe(c *http.Client, audio []byte) (int, []byte) {
	w.t.Helper()
	res, b := w.app.Upload(w.t, c, "/api/apps/"+w.appID.String()+"/transcripts", "blob", audio)
	return res.StatusCode, b
}

func TestVoice_ChromeAndSafariRecordingsBecomeQuestionsAnsweredLikeTypedOnes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	w.setVoice(false, 0)
	w.app.OpenAI.SetTranscript("  " + question + "\n")

	// Unpublished: the Admin can try voice in the Preview; a Member cannot see the App.
	if status, b := w.transcribe(member, longRecording); status != http.StatusNotFound {
		t.Errorf("a Member on an unpublished App: want 404, got %d %s", status, b)
	}
	if status, b := w.transcribe(w.c, webmRecording); status != http.StatusOK || testkit.Decode[httpapi.Transcript](t, b).Text != question {
		t.Fatalf("the Admin's Preview recording: want 200 with the question, got %d %s", status, b)
	}
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	if a := w.ask(question); a.end == nil || len(a.end.Citations) != 1 {
		t.Errorf("the transcribed question is answered in the Preview: %+v %+v", a.end, a.err)
	}

	w.publish(true)
	conv := uuid.Nil
	for _, rec := range []struct {
		name, filename, contentType string
		audio                       []byte
	}{{"Chrome webm/opus", "audio.webm", "audio/webm", webmRecording}, {"Safari mp4", "audio.m4a", "audio/mp4", mp4Recording}} {
		before := len(w.app.OpenAI.Transcriptions())
		status, b := w.transcribe(member, rec.audio)
		if status != http.StatusOK {
			t.Fatalf("%s: want 200, got %d %s", rec.name, status, b)
		}
		text := testkit.Decode[httpapi.Transcript](t, b).Text
		if text != question {
			t.Errorf("%s: want the trimmed transcript %q, got %q", rec.name, question, text)
		}
		sent := w.app.OpenAI.Transcriptions()
		if len(sent) != before+1 {
			t.Fatalf("%s: want one transcription request, got %d", rec.name, len(sent)-before)
		}
		if tr := sent[before]; tr.Model != "fake-whisper" || tr.Filename != rec.filename || tr.ContentType != rec.contentType || !bytes.Equal(tr.Audio, rec.audio) {
			t.Errorf("%s: want the bytes sent to the App's speech-to-text Model as %s %s, got %s %q %s", rec.name, rec.filename, rec.contentType, tr.Model, tr.Filename, tr.ContentType)
		}

		// The client asks the text as an ordinary question, in the same Conversation.
		w.app.OpenAI.ScriptChat("30 банковских дней [1].")
		a := w.send(member, conv, text)
		if a.end == nil || a.end.Answer != "30 банковских дней [1]." || len(a.end.Citations) != 1 || a.end.Citations[0].DocumentId != w.docs[payment] {
			t.Fatalf("%s: the transcribed question is answered from the Knowledge Base: %+v %+v", rec.name, a.end, a.err)
		}
		conv = a.start.ConversationId
	}
	if ms := w.memberConversation(member, conv).Messages; len(ms) != 4 || ms[0].Content != question || ms[2].Content != question {
		t.Errorf("both spoken questions are in the Conversation as text: %+v", ms)
	}
}

func TestVoice_FailuresAreClearAndLeaveTheConversationUntouched(t *testing.T) {
	t.Parallel()
	w := newWorld(t, false, payment)
	member := w.app.NewMember(t, w.c, "bob@example.com")
	w.publish(true)
	w.app.OpenAI.ScriptChat("30 банковских дней [1].")
	conv := w.send(member, uuid.Nil, question).start.ConversationId

	if status, b := w.transcribe(member, longRecording); status != http.StatusConflict || testkit.Decode[httpapi.Error](t, b).Error.Code != "voice_input_disabled" {
		t.Errorf("voice input off: want 409 voice_input_disabled, got %d %s", status, b)
	}
	limit := int64(len(webmRecording) + 10)
	w.setVoice(false, limit)

	errCode := func(b []byte) string { return testkit.Decode[httpapi.Error](t, b).Error.Code }
	fieldCode := func(b []byte) string {
		e := testkit.Decode[httpapi.ValidationErrors](t, b).Errors
		if len(e) != 1 || e[0].Field != "file" {
			return string(b)
		}
		return e[0].Code
	}
	tooBig := append(append([]byte{}, webmRecording...), bytes.Repeat([]byte{0}, 11)...)
	if status, b := w.transcribe(member, tooBig); status != http.StatusRequestEntityTooLarge || errCode(b) != "audio_too_large" {
		t.Errorf("a recording over the Model's limit: want 413 audio_too_large, got %d %s", status, b)
	}
	if status, b := w.transcribe(member, bytes.Repeat([]byte("not audio "), int(limit))); status != http.StatusRequestEntityTooLarge || errCode(b) != "audio_too_large" {
		t.Errorf("anything over the Model's limit, audio or not: want 413 audio_too_large, got %d %s", status, b)
	}
	if n := len(w.app.OpenAI.Transcriptions()); n != 0 {
		t.Errorf("a recording over the limit is never sent, got %d requests", n)
	}
	for _, c := range []struct {
		what  string
		audio []byte
		code  string
	}{{"not audio", []byte("just some text, not a recording"), "unsupported_file_type"}, {"an empty file", nil, "required"}} {
		if status, b := w.transcribe(member, c.audio); status != http.StatusUnprocessableEntity || fieldCode(b) != c.code {
			t.Errorf("%s: want 422 file %s, got %d %s", c.what, c.code, status, b)
		}
	}

	w.app.OpenAI.SetTranscript(strings.Repeat("слово ", 700))
	if status, b := w.transcribe(member, webmRecording); status != http.StatusUnprocessableEntity || fieldCode(b) != "question_too_long" {
		t.Errorf("a recording whose text is over 4000 characters: want 422 file question_too_long, got %d %s", status, b)
	}
	w.app.OpenAI.SetTranscript(" \n ")
	if status, b := w.transcribe(member, mp4Recording); status != http.StatusUnprocessableEntity || fieldCode(b) != "no_speech" {
		t.Errorf("silence: want 422 file no_speech, got %d %s", status, b)
	}
	w.app.OpenAI.FailTranscriptions(http.StatusBadRequest, "Invalid file format.")
	if status, b := w.transcribe(member, webmRecording); status != http.StatusBadGateway || errCode(b) != "upstream_error" {
		t.Errorf("the Model refusing the audio: want 502 upstream_error, got %d %s", status, b)
	}

	// An upload cut short (the client cancelled on a slow link) is a quiet 400.
	cut := "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"blob\"\r\n\r\n" + string(webmRecording)
	if res, err := member.Post(w.app.URL+"/api/apps/"+w.appID.String()+"/transcripts", "multipart/form-data; boundary=x", strings.NewReader(cut)); err != nil {
		t.Errorf("a cut-off upload: %v", err)
	} else {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest || errCode(b) != "bad_request" {
			t.Errorf("a cut-off upload: want 400 bad_request, got %d %s", res.StatusCode, b)
		}
	}

	// A client that gives up cancels the upstream request.
	stalled := w.app.OpenAI.Stall("/v1/audio/transcriptions")
	impatient := *member
	impatient.Timeout = time.Second
	if _, err := impatient.Post(w.app.URL+"/api/apps/"+w.appID.String()+"/transcripts", "multipart/form-data; boundary=x",
		strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"blob\"\r\n\r\n"+string(webmRecording)+"\r\n--x--\r\n")); err == nil {
		t.Error("want the stalled transcription to time out on the client")
	}
	select {
	case <-stalled:
	case <-time.After(10 * time.Second):
		t.Error("the transcription request was not cancelled when its client left")
	}

	// A provider that cannot be reached is the Model failing.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + ln.Addr().String() + "/v1"
	ln.Close()
	w.setVoiceAt(false, 0, closed)
	if status, b := w.transcribe(member, webmRecording); status != http.StatusBadGateway || errCode(b) != "upstream_error" ||
		strings.Contains(string(b), ln.Addr().String()) || strings.Contains(string(b), "127.0.0.1") {
		t.Errorf("an unreachable provider: want 502 upstream_error without the provider's address, got %d %s", status, b)
	}

	if ms := w.memberConversation(member, conv).Messages; len(ms) != 2 {
		t.Errorf("failed recordings add nothing to the Conversation: %+v", ms)
	}
	if cs := w.listConversations(member, "").Items; len(cs) != 1 {
		t.Errorf("failed recordings start no Conversation: %+v", cs)
	}
}

func TestVoice_RecordingsACrashLeftOnTheFilesVolumeAreRemovedAtStart(t *testing.T) {
	t.Parallel()
	files := t.TempDir()
	left := filepath.Join(files, "tmp", "voice-123")
	other := filepath.Join(files, "tmp", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(left), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{left, other} {
		if err := os.WriteFile(p, webmRecording, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	testkit.NewApp(t, "FILES_PATH="+files)
	if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a leftover recording is removed at start, got %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("only recordings are removed: %v", err)
	}
}
