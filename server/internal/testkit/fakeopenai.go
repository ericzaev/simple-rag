package testkit

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode"
)

// EmbeddingDim is the vector size the fake returns unless a request asks for `dimensions`.
const EmbeddingDim = 64

// FakeOpenAI is an OpenAI-compatible server for tests. Point a Model Provider's
// base URL at URL. Embeddings are deterministic bags of words, so texts sharing
// words land close together; chat replies come from a script.
type FakeOpenAI struct {
	URL string // base URL including /v1

	mu                 sync.Mutex
	replies            []string
	transcript         string
	noStructuredOutput bool
	noStreamUsage      bool
}

func NewFakeOpenAI(t *testing.T) *FakeOpenAI {
	f := &FakeOpenAI{transcript: "canned transcript"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/embeddings", f.embeddings)
	mux.HandleFunc("POST /v1/chat/completions", f.chat)
	mux.HandleFunc("POST /v1/audio/transcriptions", f.transcription)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.URL = srv.URL + "/v1"
	return f
}

// ScriptChat queues chat replies, one per completion request, in order.
// A request with nothing queued gets a 500, so unexpected model calls fail loudly.
func (f *FakeOpenAI) ScriptChat(replies ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, replies...)
}

// SetTranscript sets the text every transcription returns.
func (f *FakeOpenAI) SetTranscript(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transcript = text
}

// DisableStructuredOutput makes response_format json_schema fail with a 400, like servers without it.
func (f *FakeOpenAI) DisableStructuredOutput() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noStructuredOutput = true
}

// DisableStreamUsage drops the usage chunk from streams even when stream_options asks for it.
func (f *FakeOpenAI) DisableStreamUsage() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noStreamUsage = true
}

// Embed is the fake's embedding function, exported so tests can reason about similarity.
func Embed(text string, dim int) []float32 {
	v := make([]float32, dim)
	for _, w := range words(text) {
		h := fnv.New32a()
		h.Write([]byte(w))
		v[h.Sum32()%uint32(dim)]++
	}
	var norm float64
	for _, x := range v {
		norm += float64(x * x)
	}
	if norm == 0 {
		v[0] = 1
		return v
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(norm))
	}
	return v
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

func (f *FakeOpenAI) embeddings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model      string          `json:"model"`
		Input      json.RawMessage `json:"input"`
		Dimensions int             `json:"dimensions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openAIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var inputs []string
	if err := json.Unmarshal(req.Input, &inputs); err != nil {
		var one string
		if err := json.Unmarshal(req.Input, &one); err != nil {
			openAIError(w, http.StatusBadRequest, "input must be a string or an array of strings")
			return
		}
		inputs = []string{one}
	}
	dim := EmbeddingDim
	if req.Dimensions > 0 {
		dim = req.Dimensions
	}
	type item struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	data := make([]item, len(inputs))
	tokens := 0
	for i, in := range inputs {
		data[i] = item{"embedding", i, Embed(in, dim)}
		tokens += len(words(in))
	}
	writeJSONBody(w, map[string]any{
		"object": "list", "data": data, "model": req.Model,
		"usage": map[string]int{"prompt_tokens": tokens, "total_tokens": tokens},
	})
}

func (f *FakeOpenAI) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model          string `json:"model"`
		Stream         bool   `json:"stream"`
		ResponseFormat *struct {
			Type string `json:"type"`
		} `json:"response_format"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openAIError(w, http.StatusBadRequest, err.Error())
		return
	}
	f.mu.Lock()
	if req.ResponseFormat != nil && req.ResponseFormat.Type == "json_schema" && f.noStructuredOutput {
		f.mu.Unlock()
		openAIError(w, http.StatusBadRequest, "response_format type json_schema is not supported")
		return
	}
	if len(f.replies) == 0 {
		f.mu.Unlock()
		openAIError(w, http.StatusInternalServerError, "fake: no scripted chat reply left")
		return
	}
	reply := f.replies[0]
	f.replies = f.replies[1:]
	wantUsage := req.StreamOptions != nil && req.StreamOptions.IncludeUsage && !f.noStreamUsage
	f.mu.Unlock()

	usage := map[string]int{"prompt_tokens": 10, "completion_tokens": len(words(reply)), "total_tokens": 10 + len(words(reply))}
	if !req.Stream {
		writeJSONBody(w, map[string]any{
			"id": "chatcmpl-fake", "object": "chat.completion", "model": req.Model,
			"choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": reply}, "finish_reason": "stop"}},
			"usage":   usage,
		})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		_ = rc.Flush()
	}
	chunk := func(delta map[string]string, finish any) map[string]any {
		return map[string]any{
			"id": "chatcmpl-fake", "object": "chat.completion.chunk", "model": req.Model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		}
	}
	send(chunk(map[string]string{"role": "assistant"}, nil))
	for _, piece := range strings.SplitAfter(reply, " ") {
		if piece != "" {
			send(chunk(map[string]string{"content": piece}, nil))
		}
	}
	send(chunk(map[string]string{}, "stop"))
	if wantUsage {
		send(map[string]any{"id": "chatcmpl-fake", "object": "chat.completion.chunk", "model": req.Model, "choices": []any{}, "usage": usage})
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	_ = rc.Flush()
}

func (f *FakeOpenAI) transcription(w http.ResponseWriter, r *http.Request) {
	if _, _, err := r.FormFile("file"); err != nil {
		openAIError(w, http.StatusBadRequest, "file is required")
		return
	}
	f.mu.Lock()
	text := f.transcript
	f.mu.Unlock()
	writeJSONBody(w, map[string]string{"text": text})
}

func writeJSONBody(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func openAIError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": msg, "type": "invalid_request_error"}})
}
