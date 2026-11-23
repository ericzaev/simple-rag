package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"rag-assistant/server/internal/provider"
	"rag-assistant/server/internal/testkit"
)

var question = []provider.Message{{Role: "user", Content: "какой срок оплаты?"}}

func target(f *testkit.FakeOpenAI, model string) provider.Target {
	return provider.Target{BaseURL: f.URL, APIKey: longKey, Model: model}
}

func TestStreamChat_DeliversDeltasThenUsageWhenTheModelReportsIt(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	f.RequireAPIKey(longKey)
	f.ScriptChat("hello there world")
	tg := target(f, "fake-chat")
	tg.StreamUsage = true

	var deltas []string
	usage, err := provider.StreamChat(context.Background(), tg, question, provider.ChatParams{}, func(d string) error { deltas = append(deltas, d); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deltas, "") != "hello there world" || len(deltas) < 2 {
		t.Errorf("want the reply in several deltas, got %q", deltas)
	}
	if usage == nil || usage.CompletionTokens != 3 || usage.TotalTokens == 0 {
		t.Errorf("want usage, got %+v", usage)
	}
}

func TestStreamChat_WithoutStreamUsageStillStreamsAndReportsNoUsage(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	f.DisableStreamUsage() // the fake now refuses stream_options
	f.ScriptChat("only text")

	var got string
	usage, err := provider.StreamChat(context.Background(), target(f, "fake-chat"), question, provider.ChatParams{}, func(d string) error { got += d; return nil })
	if err != nil || got != "only text" || usage != nil {
		t.Errorf("want the text and no usage, got %q %+v %v", got, usage, err)
	}
}

func TestStreamChat_AnErrorSentMidStreamIsAnUpstreamErrorAfterThePartialAnswer(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	f.FailStreams("the model ran out of memory")
	f.ScriptChat("hello there world")

	var got string
	_, err := provider.StreamChat(context.Background(), target(f, "fake-chat"), question, provider.ChatParams{}, func(d string) error { got += d; return nil })
	var up *provider.UpstreamError
	if !errors.As(err, &up) || !strings.Contains(up.Message, "ran out of memory") {
		t.Errorf("want an UpstreamError with the server's message, got %v", err)
	}
	if got != "hello " {
		t.Errorf("want the partial answer delivered before the error, got %q", got)
	}
}

func TestStreamChat_AStreamThatEndsWithoutDoneIsCut(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	f.CutStreams()
	f.ScriptChat("hello there world")
	var got string
	if _, err := provider.StreamChat(context.Background(), target(f, "fake-chat"), question, provider.ChatParams{}, func(d string) error { got += d; return nil }); !errors.Is(err, provider.ErrStreamCut) || got != "hello " {
		t.Errorf("want ErrStreamCut after the partial answer, got %v and %q", err, got)
	}

	// A server that ignores stream: true and answers with plain JSON never sends [DONE] either.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`))
	}))
	defer plain.Close()
	if _, err := provider.StreamChat(context.Background(), provider.Target{BaseURL: plain.URL, Model: "m"}, question, provider.ChatParams{}, func(string) error { return nil }); !errors.Is(err, provider.ErrStreamCut) {
		t.Errorf("a 200 that is not SSE: want ErrStreamCut, got %v", err)
	}
}

func TestChatJSON_UsesJSONSchemaWithStructuredOutputAndJSONModeWithout(t *testing.T) {
	t.Parallel()
	schema := json.RawMessage(`{"type":"object","properties":{"category":{"type":"string"}},"required":["category"]}`)

	f := testkit.NewFakeOpenAI(t)
	f.ScriptJSON(`{"category":"contracts"}`)
	tg := target(f, "fake-chat")
	tg.StructuredOutput = true
	out, usage, err := provider.ChatJSON(context.Background(), tg, question, "classification", schema)
	if err != nil || string(out) != `{"category":"contracts"}` || usage == nil || usage.TotalTokens == 0 {
		t.Errorf("structured output: got %s %+v %v", out, usage, err)
	}

	gap := testkit.NewFakeOpenAI(t)
	gap.DisableStructuredOutput() // json_schema now fails with a 400
	gap.ScriptJSON(`{"category":"traffic"}`, "not json at all")
	out, _, err = provider.ChatJSON(context.Background(), target(gap, "fake-chat"), question, "classification", schema)
	if err != nil || string(out) != `{"category":"traffic"}` {
		t.Errorf("JSON mode fallback: got %s %v", out, err)
	}
	if _, _, err := provider.ChatJSON(context.Background(), target(gap, "fake-chat"), question, "classification", schema); !errors.Is(err, provider.ErrNotJSON) {
		t.Errorf("a reply that is not JSON: want ErrNotJSON, got %v", err)
	}
}

func TestEmbed_ReturnsOneVectorPerInputInOrder(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	inputs := []string{"срок оплаты договора", "дорожный знак"}
	vecs, err := provider.Embed(context.Background(), target(f, "fake-embedding"), inputs)
	if err != nil || len(vecs) != 2 {
		t.Fatalf("got %d vectors, %v", len(vecs), err)
	}
	for i, in := range inputs {
		want := testkit.Embed(in, testkit.EmbeddingDim)
		if len(vecs[i]) != len(want) || vecs[i][0] != want[0] || vecs[i][len(want)-1] != want[len(want)-1] {
			t.Errorf("vector %d is not the embedding of %q", i, in)
		}
	}
}

func TestEmbed_RefusesAnAnswerWithAMissingOrRepeatedVector(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"repeated index":  `[{"index":0,"embedding":[1]},{"index":0,"embedding":[2]}]`,
		"index too large": `[{"index":0,"embedding":[1]},{"index":2,"embedding":[2]}]`,
		"empty vector":    `[{"index":0,"embedding":[1]},{"index":1,"embedding":[]}]`,
		"one short":       `[{"index":0,"embedding":[1]}]`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":` + data + `}`))
		}))
		vecs, err := provider.Embed(context.Background(), provider.Target{BaseURL: srv.URL, Model: "m"}, []string{"a", "b"})
		srv.Close()
		if err == nil {
			t.Errorf("%s: want an error, got %v", name, vecs)
		}
	}
}

func TestTranscribe_UploadsTheAudioAndReturnsTheTranscript(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	f.SetTranscript("какой срок оплаты")
	text, err := provider.Transcribe(context.Background(), target(f, "fake-whisper"), "Запись совещания.WEBM", strings.NewReader("audio bytes"), 11)
	if err != nil || text != "какой срок оплаты" {
		t.Errorf("got %q %v", text, err)
	}
	if got := f.Transcriptions(); len(got) != 1 || got[0].Model != "fake-whisper" || got[0].Filename != "audio.webm" ||
		got[0].ContentType != "audio/webm" || string(got[0].Audio) != "audio bytes" {
		t.Errorf("want the audio sent as audio.webm, audio/webm, with the model's name, got %+v", got)
	}
}

func TestTranscribe_AudioOverTheModelsMaxFileSizeIsRefusedWithoutBeingSent(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	tg := target(f, "fake-whisper")
	tg.MaxFileSize = 10
	_, err := provider.Transcribe(context.Background(), tg, "q.webm", strings.NewReader("audio bytes"), 11)
	var tooLarge provider.FileTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != 10 || tooLarge.Size != 11 || tooLarge.Model != "fake-whisper" {
		t.Errorf("want a FileTooLargeError naming the limit, got %v", err)
	}
	if got := f.Transcriptions(); len(got) != 0 {
		t.Errorf("audio over the limit is never sent, got %d requests", len(got))
	}
	if _, err := provider.Transcribe(context.Background(), tg, "q.webm", strings.NewReader("audio byte"), 10); err != nil {
		t.Errorf("audio exactly at the limit is sent, got %v", err)
	}
}

func TestClient_ReportsUpstreamErrorsWithStatusAndMessage(t *testing.T) {
	t.Parallel()
	f := testkit.NewFakeOpenAI(t)
	f.RequireAPIKey("sk-the-right-one")
	_, err := provider.Embed(context.Background(), target(f, "fake-embedding"), []string{"x"})
	var up *provider.UpstreamError
	if !errors.As(err, &up) || up.Status != 401 || !strings.Contains(up.Message, "Incorrect API key") {
		t.Errorf("want a 401 UpstreamError, got %v", err)
	}
}

func TestTranscribe_AnUnreachableProviderOrAnUnreadableReplyIsAnUpstreamError(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + ln.Addr().String() + "/v1"
	ln.Close()
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>gateway</html>")) }))
	t.Cleanup(html.Close)
	for name, baseURL := range map[string]string{"closed port": closed, "200 with HTML": html.URL} {
		_, err := provider.Transcribe(context.Background(), provider.Target{BaseURL: baseURL, Model: "m"}, "q.webm", strings.NewReader("audio"), 5)
		var up *provider.UpstreamError
		if !errors.As(err, &up) || up.Status != 0 || up.Message == "" {
			t.Errorf("%s: want an UpstreamError without a status, got %v", name, err)
		}
	}
}

func TestClient_CancellingTheContextCancelsTheUpstreamRequest(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(context.Context, provider.Target, context.CancelFunc) error{
		"stream chat": func(ctx context.Context, tg provider.Target, cancel context.CancelFunc) error {
			// The client goes away after the first delta, mid-stream.
			_, err := provider.StreamChat(ctx, tg, question, provider.ChatParams{}, func(string) error { cancel(); return nil })
			return err
		},
		"json chat": func(ctx context.Context, tg provider.Target, _ context.CancelFunc) error {
			_, _, err := provider.ChatJSON(ctx, tg, question, "x", json.RawMessage(`{"type":"object"}`))
			return err
		},
		"embeddings": func(ctx context.Context, tg provider.Target, _ context.CancelFunc) error {
			_, err := provider.Embed(ctx, tg, []string{"x"})
			return err
		},
		"transcription": func(ctx context.Context, tg provider.Target, _ context.CancelFunc) error {
			_, err := provider.Transcribe(ctx, tg, "q.webm", strings.NewReader("audio"), 5)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := testkit.NewFakeOpenAI(t)
			f.ScriptChat("a reply that never finishes")
			f.ScriptJSON(`{}`)
			abandoned := f.Stall()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()

			done := make(chan error, 1)
			go func() { done <- call(ctx, target(f, "m"), cancel) }()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("want a context error, got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the call ignored its cancelled context")
			}
			select {
			case <-abandoned:
			case <-time.After(5 * time.Second):
				t.Error("the upstream request was not cancelled")
			}
		})
	}
}

func TestAudioName_TellsRecordingsFromLookalikesByTheirFirstBytes(t *testing.T) {
	ftyp := func(brand string) []byte { return []byte("\x00\x00\x00\x1cftyp" + brand + "\x00\x00\x02\x00") }
	for _, c := range []struct {
		what string
		head []byte
		want string
	}{
		{"Chrome WebM", []byte("\x1a\x45\xdf\xa3\x9f\x42\x86\x81"), "audio.webm"},
		{"Safari MP4 (iso5)", ftyp("iso5"), "audio.m4a"},
		{"MP4 isom", ftyp("isom"), "audio.m4a"},
		{"MP4 mp42", ftyp("mp42"), "audio.m4a"},
		{"M4A", ftyp("M4A "), "audio.m4a"},
		{"HEIC image", ftyp("heic"), ""},
		{"AVIF image", ftyp("avif"), ""},
		{"HEIF image", ftyp("mif1"), ""},
		{"QuickTime", ftyp("qt  "), ""},
		{"Ogg", []byte("OggS\x00\x02"), "audio.ogg"},
		{"WAV", []byte("RIFF\x24\x00\x00\x00WAVEfmt "), "audio.wav"},
		{"MP3 with ID3", []byte("ID3\x04\x00"), "audio.mp3"},
		{"bare MP3 frame", []byte{0xff, 0xfb, 0x90, 0x64}, "audio.mp3"},
		{"ADTS AAC (MPEG-4)", []byte{0xff, 0xf1, 0x50, 0x80}, ""},
		{"ADTS AAC (MPEG-2)", []byte{0xff, 0xf9, 0x50, 0x80}, ""},
		{"text", []byte("just some text"), ""},
		{"too short", []byte{0xff}, ""},
	} {
		if got := provider.AudioName(c.head); got != c.want {
			t.Errorf("%s: want %q, got %q", c.what, c.want, got)
		}
	}
}
