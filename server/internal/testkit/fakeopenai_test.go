package testkit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

func post(t *testing.T, url, contentType string, body io.Reader) (int, []byte) {
	t.Helper()
	res, err := http.Post(url, contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func postJSON(t *testing.T, url string, v any) (int, []byte) {
	b, _ := json.Marshal(v)
	return post(t, url, "application/json", bytes.NewReader(b))
}

func cosine(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func TestFakeOpenAI_EmbeddingsAreDeterministicAndShareWordsMeansClose(t *testing.T) {
	f := NewFakeOpenAI(t)
	status, body := postJSON(t, f.URL+"/embeddings", map[string]any{"model": "e", "input": []string{"срок оплаты договора", "срок оплаты договора", "дорожный знак"}})
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	var res struct {
		Data []struct{ Embedding []float32 } `json:"data"`
	}
	_ = json.Unmarshal(body, &res)
	if len(res.Data) != 3 || len(res.Data[0].Embedding) != EmbeddingDim {
		t.Fatalf("unexpected shape: %s", body)
	}
	if c := cosine(res.Data[0].Embedding, res.Data[1].Embedding); c < 0.999 {
		t.Errorf("same text should embed identically, cosine %v", c)
	}
	if near, far := cosine(Embed("срок оплаты", EmbeddingDim), res.Data[0].Embedding), cosine(res.Data[2].Embedding, res.Data[0].Embedding); near <= far {
		t.Errorf("shared words should be closer: near %v far %v", near, far)
	}
}

func TestFakeOpenAI_ScriptedChatStreamsWithSwitchableUsage(t *testing.T) {
	f := NewFakeOpenAI(t)
	f.ScriptChat("hello there world", "again")
	f.ScriptJSON(`{"category":"contracts"}`) // JSON requests have their own script

	status, body := postJSON(t, f.URL+"/chat/completions", map[string]any{"model": "c", "messages": []any{}, "response_format": map[string]string{"type": "json_schema"}})
	if status != 200 || !strings.Contains(string(body), `{\"category\":\"contracts\"}`) {
		t.Fatalf("non-stream: %d %s", status, body)
	}
	if len(f.JSONRequests()) != 1 || len(f.ChatRequests()) != 0 {
		t.Errorf("a JSON request is recorded apart from chat requests: %d JSON, %d chat", len(f.JSONRequests()), len(f.ChatRequests()))
	}

	stream := func() (content string, usage bool) {
		status, body := postJSON(t, f.URL+"/chat/completions", map[string]any{"model": "c", "stream": true, "stream_options": map[string]bool{"include_usage": true}})
		if status != 200 {
			t.Fatalf("stream: %d %s", status, body)
		}
		sc := bufio.NewScanner(bytes.NewReader(body))
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok || data == "[DONE]" {
				continue
			}
			var chunk struct {
				Choices []struct{ Delta struct{ Content string } } `json:"choices"`
				Usage   *struct{}                                  `json:"usage"`
			}
			_ = json.Unmarshal([]byte(data), &chunk)
			for _, c := range chunk.Choices {
				content += c.Delta.Content
			}
			usage = usage || chunk.Usage != nil
		}
		return content, usage
	}
	if content, usage := stream(); content != "hello there world" || !usage {
		t.Errorf("stream: got %q usage=%v", content, usage)
	}
	f.DisableStreamUsage()
	if status, _ := postJSON(t, f.URL+"/chat/completions", map[string]any{"model": "c", "stream": true, "stream_options": map[string]bool{"include_usage": true}}); status != 400 {
		t.Errorf("stream_options without stream usage: want 400, got %d", status)
	}
	if status, _ := postJSON(t, f.URL+"/chat/completions", map[string]any{"model": "c"}); status != 200 {
		t.Errorf("leftover scripted reply: want 200, got %d", status)
	}
	if status, _ := postJSON(t, f.URL+"/chat/completions", map[string]any{"model": "c"}); status != 500 {
		t.Errorf("unscripted call: want 500, got %d", status)
	}

	f.DisableStructuredOutput()
	f.ScriptChat("unused")
	if status, _ := postJSON(t, f.URL+"/chat/completions", map[string]any{"model": "c", "response_format": map[string]string{"type": "json_schema"}}); status != 400 {
		t.Errorf("json_schema without structured output: want 400, got %d", status)
	}
}

func TestFakeOpenAI_TranscriptionIsCanned(t *testing.T) {
	f := NewFakeOpenAI(t)
	f.SetTranscript("какой срок оплаты")
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "whisper")
	fw, _ := mw.CreateFormFile("file", "q.webm")
	_, _ = fw.Write([]byte("audio"))
	_ = mw.Close()
	status, body := post(t, f.URL+"/audio/transcriptions", mw.FormDataContentType(), &buf)
	if status != 200 || !strings.Contains(string(body), "какой срок оплаты") {
		t.Errorf("%d %s", status, body)
	}
}
