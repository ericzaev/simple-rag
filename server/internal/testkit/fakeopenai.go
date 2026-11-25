package testkit

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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
	jsonReplies        []string // for requests with a response_format: Classification, Suggested Questions
	jsonDelay          time.Duration
	transcript         string
	noStructuredOutput bool
	noStreamUsage      bool
	apiKey             string
	stalled            chan string
	stallPaths         []string // empty stalls every path
	chatRequests       []json.RawMessage
	jsonRequests       []json.RawMessage
	held               chan struct{} // embeddings wait until it is closed
	heldText           string        // when set, only embeddings with an input containing it wait
	embedError         int           // when set, embeddings answer this status once released
	embedErrorModel    string        // when set, only embeddings with this Model fail
	streamError        string        // sent mid-stream when set
	streamCut          bool
	pieceRunes         int                // when set, replies stream in pieces of this many runes instead of word by word
	embeddingRequests  []EmbeddingRequest // every embeddings request so far
	embeddingDims      map[string]int     // by model name; EmbeddingDim when absent
	transcriptions     []Transcription
	transcribeError    *struct {
		status  int
		message string
	}
}

// EmbeddingRequest is one request the fake's embeddings endpoint received.
type EmbeddingRequest struct {
	Model  string
	Inputs []string
}

// Transcription is one request the fake's transcription endpoint received.
type Transcription struct {
	Model, Filename, ContentType string
	Audio                        []byte
}

func NewFakeOpenAI(t *testing.T) *FakeOpenAI {
	f := &FakeOpenAI{transcript: "canned transcript"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", f.models)
	mux.HandleFunc("POST /v1/embeddings", f.embeddings)
	mux.HandleFunc("POST /v1/chat/completions", f.chat)
	mux.HandleFunc("POST /v1/audio/transcriptions", f.transcription)
	srv := httptest.NewServer(f.checkKey(mux))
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

// ScriptJSON queues replies to chat requests that ask for JSON (a response_format, as
// Classification does), one per request, in order. They are kept apart from ScriptChat's
// answers, so a test scripts the two independently. A JSON request with nothing queued gets
// a 500.
func (f *FakeOpenAI) ScriptJSON(replies ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jsonReplies = append(f.jsonReplies, replies...)
}

// DelayJSON makes every later reply to a JSON request take d, so a test can see the call's time counted.
func (f *FakeOpenAI) DelayJSON(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jsonDelay = d
}

// JSONRequests returns the body of every chat request that asked for JSON so far, in order.
// ChatRequests does not include them.
func (f *FakeOpenAI) JSONRequests() []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.jsonRequests)
}

// SetTranscript sets the text every transcription returns.
func (f *FakeOpenAI) SetTranscript(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transcript = text
}

// FailTranscriptions makes every later transcription answer status with message, as a
// server does that cannot decode the audio (400) or is down (5xx).
func (f *FakeOpenAI) FailTranscriptions(status int, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transcribeError = &struct {
		status  int
		message string
	}{status, message}
}

// FailEmbeddings makes every later embeddings request, once HoldEmbeddings releases it, answer
// status, as a provider that is down (5xx) or refuses (4xx) does; 0 makes them succeed again.
func (f *FakeOpenAI) FailEmbeddings(status int) { f.FailEmbeddingsOf("", status) }

// FailEmbeddingsOf is FailEmbeddings for the Model named model only; "" is every Model.
func (f *FakeOpenAI) FailEmbeddingsOf(model string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.embedError, f.embedErrorModel = status, model
}

// Transcriptions returns every transcription request so far, in order.
func (f *FakeOpenAI) Transcriptions() []Transcription {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.transcriptions)
}

// DisableStructuredOutput makes response_format json_schema fail with a 400, like servers without it.
func (f *FakeOpenAI) DisableStructuredOutput() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noStructuredOutput = true
}

// DisableStreamUsage makes requests with stream_options fail with a 400, like servers that
// cannot report usage at the end of a stream.
func (f *FakeOpenAI) DisableStreamUsage() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noStreamUsage = true
}

// FailStreams makes every later chat stream send its first delta, then an error chunk
// with message, and end, as vLLM, LiteLLM and OpenRouter do when generation fails.
func (f *FakeOpenAI) FailStreams(message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streamError = message
}

// CutStreams makes every later chat stream end after its first delta, without [DONE].
func (f *FakeOpenAI) CutStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streamCut = true
}

// SplitStreams makes every later chat stream send its reply in pieces of n runes, so a test
// can see words, and Image markers, arrive cut across deltas.
func (f *FakeOpenAI) SplitStreams(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pieceRunes = n
}

// EmbeddingInputs returns every text sent for embedding so far, in order.
func (f *FakeOpenAI) EmbeddingInputs() []string {
	var out []string
	for _, r := range f.EmbeddingRequests() {
		out = append(out, r.Inputs...)
	}
	return out
}

// EmbeddingRequests returns every embeddings request so far, in order.
func (f *FakeOpenAI) EmbeddingRequests() []EmbeddingRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.embeddingRequests)
}

// SetEmbeddingDim makes the embedding Model named model return vectors of dim, so Knowledge
// Bases on different Models have different dimensions.
func (f *FakeOpenAI) SetEmbeddingDim(model string, dim int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.embeddingDims == nil {
		f.embeddingDims = map[string]int{}
	}
	f.embeddingDims[model] = dim
}

// RequireAPIKey makes every request without `Authorization: Bearer <key>` fail with a 401.
func (f *FakeOpenAI) RequireAPIKey(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apiKey = key
}

// Stall makes every later request to paths (every path when none are given, e.g.
// "/v1/chat/completions") hang before answering (a chat stream after its first delta)
// until its client goes away. The path of each abandoned request arrives on the
// returned channel, so a test can see that the upstream call was really cancelled.
func (f *FakeOpenAI) Stall(paths ...string) <-chan string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stalled = make(chan string, 16)
	f.stallPaths = paths
	return f.stalled
}

// ChatRequests returns the body of every chat completion request so far, in order.
func (f *FakeOpenAI) ChatRequests() []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.chatRequests)
}

// HoldEmbeddings makes every later embeddings request wait until release is called, so a
// test can observe work in progress (a Document `indexing`).
func (f *FakeOpenAI) HoldEmbeddings() (release func()) { return f.HoldEmbeddingsOf("") }

// HoldEmbeddingsOf is HoldEmbeddings for requests with an input containing text only, so a test
// can stop one Document's indexing while other embeddings go through.
func (f *FakeOpenAI) HoldEmbeddingsOf(text string) (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan struct{})
	f.held, f.heldText = ch, text
	return sync.OnceFunc(func() {
		f.mu.Lock()
		f.held, f.heldText = nil, ""
		f.mu.Unlock()
		close(ch)
	})
}

// stall blocks until the client disconnects when Stall is on, and reports whether it did.
func (f *FakeOpenAI) stall(r *http.Request) bool {
	f.mu.Lock()
	ch, paths := f.stalled, f.stallPaths
	f.mu.Unlock()
	if ch == nil || len(paths) > 0 && !slices.Contains(paths, r.URL.Path) {
		return false
	}
	// net/http notices a disconnect only once the body has been read to EOF, and the
	// JSON and multipart readers can stop just short of it.
	_, _ = io.Copy(io.Discard, r.Body)
	select {
	case <-r.Context().Done():
		ch <- r.URL.Path
	case <-time.After(30 * time.Second): // the client never left: the test sees no cancellation
	}
	return true
}

func (f *FakeOpenAI) checkKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		key := f.apiKey
		f.mu.Unlock()
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			openAIError(w, http.StatusUnauthorized, "Incorrect API key provided")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (f *FakeOpenAI) models(w http.ResponseWriter, r *http.Request) {
	if f.stall(r) {
		return
	}
	data := []any{}
	for _, id := range []string{"fake-chat", "fake-embedding", "fake-whisper"} {
		data = append(data, map[string]string{"id": id, "object": "model", "owned_by": "fake"})
	}
	writeJSONBody(w, map[string]any{"object": "list", "data": data})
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
	if f.stall(r) {
		return
	}
	f.mu.Lock()
	held := f.held
	if f.heldText != "" && !slices.ContainsFunc(inputs, func(in string) bool { return strings.Contains(in, f.heldText) }) {
		held = nil
	}
	f.embeddingRequests = append(f.embeddingRequests, EmbeddingRequest{req.Model, inputs})
	dim := cmp.Or(f.embeddingDims[req.Model], EmbeddingDim)
	f.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	status := f.embedError
	if f.embedErrorModel != "" && f.embedErrorModel != req.Model {
		status = 0
	}
	f.mu.Unlock()
	if status != 0 {
		openAIError(w, status, "fake: embeddings fail")
		return
	}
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
	raw, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		openAIError(w, http.StatusBadRequest, err.Error())
		return
	}
	f.mu.Lock()
	queue, requests := &f.replies, &f.chatRequests
	if req.ResponseFormat != nil {
		queue, requests = &f.jsonReplies, &f.jsonRequests
	}
	*requests = append(*requests, raw)
	if req.ResponseFormat != nil && req.ResponseFormat.Type == "json_schema" && f.noStructuredOutput {
		f.mu.Unlock()
		openAIError(w, http.StatusBadRequest, "response_format type json_schema is not supported")
		return
	}
	if req.StreamOptions != nil && f.noStreamUsage {
		f.mu.Unlock()
		openAIError(w, http.StatusBadRequest, "stream_options is not supported")
		return
	}
	if len(*queue) == 0 {
		f.mu.Unlock()
		openAIError(w, http.StatusInternalServerError, "fake: no scripted chat reply left")
		return
	}
	reply := (*queue)[0]
	*queue = (*queue)[1:]
	wantUsage := req.StreamOptions != nil && req.StreamOptions.IncludeUsage
	streamError, streamCut, pieceRunes := f.streamError, f.streamCut, f.pieceRunes
	var delay time.Duration
	if req.ResponseFormat != nil {
		delay = f.jsonDelay
	}
	f.mu.Unlock()
	select {
	case <-time.After(delay):
	case <-r.Context().Done():
		return
	}

	if !req.Stream && f.stall(r) {
		return
	}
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
	pieces := strings.SplitAfter(reply, " ")
	if pieceRunes > 0 {
		pieces = nil
		for rs := []rune(reply); len(rs) > 0; rs = rs[min(pieceRunes, len(rs)):] {
			pieces = append(pieces, string(rs[:min(pieceRunes, len(rs))]))
		}
	}
	for i, piece := range pieces {
		if piece != "" {
			send(chunk(map[string]string{"content": piece}, nil))
		}
		if i == 0 && f.stall(r) {
			return
		}
		if i == 0 && streamError != "" {
			send(map[string]any{"error": map[string]string{"message": streamError, "type": "server_error"}})
			return
		}
		if i == 0 && streamCut {
			return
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
	file, hdr, err := r.FormFile("file")
	if err != nil {
		openAIError(w, http.StatusBadRequest, "file is required")
		return
	}
	audio, err := io.ReadAll(file)
	if err != nil {
		openAIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if f.stall(r) {
		return
	}
	f.mu.Lock()
	text, fail := f.transcript, f.transcribeError
	f.transcriptions = append(f.transcriptions, Transcription{r.FormValue("model"), hdr.Filename, hdr.Header.Get("Content-Type"), audio})
	f.mu.Unlock()
	if fail != nil {
		openAIError(w, fail.status, fail.message)
		return
	}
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
