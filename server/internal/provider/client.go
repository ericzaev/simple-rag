package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"
)

// Target is one Model reached through its Model Provider: everything a call needs.
type Target struct {
	BaseURL          string
	APIKey           string
	Model            string
	StructuredOutput bool
	StreamUsage      bool
	MaxFileSize      int64 // the most audio bytes Transcribe sends; 0 for no limit
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type TokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// UpstreamError is a non-2xx answer from the provider, or, with Status 0, no usable answer at
// all: it could not be reached (dial, DNS, TLS) or its reply could not be read.
type UpstreamError struct {
	Status     int
	Message    string // for Admins and logs: with Status 0 it can name the provider's host
	Unreadable bool   // Status 0: a reply came but could not be read; otherwise none came
}

func (e *UpstreamError) Error() string {
	if e.Status == 0 {
		return "provider failed: " + e.Message
	}
	return fmt.Sprintf("provider answered %d: %s", e.Status, e.Message)
}

// FileTooLargeError means audio is over its speech-to-text Model's max file size, so it is
// not sent. Audio is never split.
type FileTooLargeError struct {
	Model       string
	Size, Limit int64 // Size is 0 when the reader stopped past Limit, so only "over" is known
}

func (e FileTooLargeError) Error() string {
	return fmt.Sprintf("the audio is over the %d-byte (%.1f MiB) limit of the speech-to-text Model %s; audio is never split, so shorten or compress it",
		e.Limit, float64(e.Limit)/(1<<20), e.Model)
}

// audioTypes are the audio formats a speech-to-text Model takes, by extension.
var audioTypes = map[string]string{
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".webm": "audio/webm",
}

// IsAudio reports whether a file named like name is audio Transcribe can send.
func IsAudio(name string) bool { return audioTypes[strings.ToLower(filepath.Ext(name))] != "" }

// audioBrands are the ftyp major brands of MP4 audio, Safari's MediaRecorder output among
// them (iso5/isom/mp42). Others (heic, avif, mif1, qt) are images or QuickTime, so refused.
var audioBrands = map[string]bool{
	"M4A ": true, "M4B ": true, "mp41": true, "mp42": true, "isom": true, "iso2": true, "iso5": true, "iso6": true, "dash": true,
}

// AudioName is the name to give Transcribe for audio starting with head, judged from its
// container rather than a claimed type: a browser's recording arrives as a Blob with no
// reliable name. "" means none of the audioTypes.
func AudioName(head []byte) string {
	h := string(head)
	switch {
	case strings.HasPrefix(h, "\x1a\x45\xdf\xa3"): // EBML: WebM from Chrome and Firefox MediaRecorder
		return "audio.webm"
	case len(h) >= 12 && h[4:8] == "ftyp" && audioBrands[h[8:12]]: // ISO BMFF: MP4 from Safari MediaRecorder, .m4a
		return "audio.m4a"
	case strings.HasPrefix(h, "OggS"):
		return "audio.ogg"
	case len(h) >= 12 && h[:4] == "RIFF" && h[8:12] == "WAVE":
		return "audio.wav"
	// MP3 with a tag, or a bare frame; layer bits 00 are ADTS AAC (0xFFF1, 0xFFF9), not MP3.
	case strings.HasPrefix(h, "ID3"), len(h) >= 2 && h[0] == 0xff && h[1]&0xe0 == 0xe0 && h[1]&0x06 != 0:
		return "audio.mp3"
	}
	return ""
}

// ErrNotJSON means ChatJSON got a reply that does not parse as JSON.
var ErrNotJSON = errors.New("the model's reply is not valid JSON")

// ErrStreamCut means a chat stream ended without [DONE], so the answer may be cut off.
var ErrStreamCut = errors.New("the chat stream ended before it was complete")

// ChatParams are optional sampling settings; nil leaves the provider's default.
type ChatParams struct {
	Temperature *float32
	MaxTokens   *int
}

// StreamChat streams a chat completion, calling onDelta with each piece of content.
// It returns the usage when the Target supports streamed usage, and nil otherwise.
// An error from onDelta stops the stream and is returned. An error the server sends
// mid-stream is an UpstreamError, and a stream that ends without [DONE] is ErrStreamCut;
// in both cases the deltas already delivered are a partial answer.
func StreamChat(ctx context.Context, t Target, msgs []Message, p ChatParams, onDelta func(string) error) (*TokenUsage, error) {
	body := map[string]any{"model": t.Model, "messages": msgs, "stream": true}
	if p.Temperature != nil {
		body["temperature"] = *p.Temperature
	}
	if p.MaxTokens != nil {
		body["max_tokens"] = *p.MaxTokens
	}
	if t.StreamUsage {
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	res, err := postJSON(ctx, t, "/chat/completions", body)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	var usage *TokenUsage
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			return usage, nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct{ Content string } `json:"delta"`
			} `json:"choices"`
			Usage *TokenUsage `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return nil, fmt.Errorf("decoding stream chunk: %w", err)
		}
		if chunk.Error != nil {
			return nil, &UpstreamError{Status: res.StatusCode, Message: redact(t, chunk.Error.Message)}
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content == "" {
				continue
			}
			if err := onDelta(c.Delta.Content); err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading stream: %w", err)
	}
	return nil, ErrStreamCut
}

// ChatJSON asks for a reply in JSON matching schema: with response_format json_schema
// when the Target supports structured output, and otherwise with JSON mode and the
// schema spelled out in a system message. The caller validates the reply against the
// schema; a reply that is not JSON at all is ErrNotJSON. The usage is nil when the provider
// reported none, and is returned alongside ErrNotJSON too: the tokens were spent.
func ChatJSON(ctx context.Context, t Target, msgs []Message, name string, schema json.RawMessage) (json.RawMessage, *TokenUsage, error) {
	body := map[string]any{"model": t.Model}
	if t.StructuredOutput {
		body["messages"] = msgs
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": name, "schema": schema, "strict": true}}
	} else {
		hint := Message{Role: "system", Content: "Reply with one JSON object that matches this JSON Schema:\n" + string(schema)}
		body["messages"] = append([]Message{hint}, msgs...)
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
		Usage *TokenUsage `json:"usage"`
	}
	if err := callJSON(ctx, t, "/chat/completions", body, &out); err != nil {
		return nil, nil, err
	}
	if len(out.Choices) == 0 {
		return nil, out.Usage, errors.New("provider returned no choices")
	}
	content := strings.TrimSpace(out.Choices[0].Message.Content)
	if !json.Valid([]byte(content)) {
		return nil, out.Usage, ErrNotJSON
	}
	return json.RawMessage(content), out.Usage, nil
}

// Embed returns one vector per input, in input order.
func Embed(ctx context.Context, t Target, inputs []string) ([][]float32, error) {
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := callJSON(ctx, t, "/embeddings", map[string]any{"model": t.Model, "input": inputs}, &out); err != nil {
		return nil, err
	}
	if len(out.Data) != len(inputs) {
		return nil, fmt.Errorf("provider returned %d embeddings for %d inputs", len(out.Data), len(inputs))
	}
	vecs := make([][]float32, len(inputs))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vecs) || vecs[d.Index] != nil || len(d.Embedding) == 0 {
			return nil, fmt.Errorf("provider returned a missing, repeated or out-of-range embedding at index %d", d.Index)
		}
		vecs[d.Index] = d.Embedding
	}
	return vecs, nil // len(Data) == len(inputs) and no repeats, so every slot is filled
}

// Transcribe uploads size bytes of audio as multipart to the speech-to-text Model and returns
// its Transcript. The audio is streamed, never held in memory whole. It goes as audio.<ext>
// with its audio type, taken from filename's extension, so the user's file name stays here.
// Audio over the Target's MaxFileSize is a FileTooLargeError and is never sent.
func Transcribe(ctx context.Context, t Target, filename string, audio io.Reader, size int64) (string, error) {
	if t.MaxFileSize > 0 && size > t.MaxFileSize {
		return "", FileTooLargeError{t.Model, size, t.MaxFileSize}
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if audioTypes[ext] == "" {
		return "", fmt.Errorf("%q is not an audio file name", filename)
	}
	part := textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="audio` + ext + `"`},
		"Content-Type":        {audioTypes[ext]},
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		pw.CloseWithError(func() error {
			if err := mw.WriteField("model", t.Model); err != nil {
				return err
			}
			fw, err := mw.CreatePart(part)
			if err != nil {
				return err
			}
			if _, err := io.Copy(fw, audio); err != nil {
				return err
			}
			return mw.Close()
		}())
	}()
	res, err := send(ctx, t, http.MethodPost, "/audio/transcriptions", mw.FormDataContentType(), pr)
	if err != nil {
		pr.Close()
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &UpstreamError{Message: "the transcription reply is not the expected JSON: " + err.Error(), Unreadable: true}
	}
	return out.Text, nil
}

// listModels returns the model ids at GET {base_url}/models.
func listModels(ctx context.Context, t Target) ([]string, error) {
	res, err := send(ctx, t, http.MethodGet, "/models", "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decoding model list: %w", err)
	}
	ids := make([]string, len(out.Data))
	for i, d := range out.Data {
		ids[i] = d.ID
	}
	return ids, nil
}

func callJSON(ctx context.Context, t Target, path string, body, out any) error {
	res, err := postJSON(ctx, t, path, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	return nil
}

func postJSON(ctx context.Context, t Target, path string, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encoding %s request: %w", path, err)
	}
	return send(ctx, t, http.MethodPost, path, "application/json", bytes.NewReader(b))
}

// send makes the request and turns a non-2xx answer into an UpstreamError. The caller closes the body.
func send(ctx context.Context, t Target, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, t.BaseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("building %s request: %w", path, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if t.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.APIKey)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &UpstreamError{Message: redact(t, "could not reach it: "+err.Error())}
	}
	if res.StatusCode/100 == 2 {
		return res, nil
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	var e struct {
		Error struct{ Message string } `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		msg = e.Error.Message
	}
	if msg == "" {
		msg = http.StatusText(res.StatusCode)
	}
	return nil, &UpstreamError{Status: res.StatusCode, Message: redact(t, msg)}
}

// redact masks the API key where a server echoes it back, and shortens the message.
// Keys under 8 characters are left alone: replacing them would garble ordinary words.
func redact(t Target, msg string) string {
	if len(t.APIKey) >= 8 {
		msg = strings.ReplaceAll(msg, t.APIKey, maskKey(t.APIKey))
	}
	if r := []rune(msg); len(r) > 300 {
		msg = string(r[:300]) + "…"
	}
	return msg
}
