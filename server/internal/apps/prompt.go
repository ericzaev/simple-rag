package apps

import (
	"errors"
	"fmt"
	"strings"
	"text/template"
)

// PromptData is what an App's system prompt template sees. chat fills Context and each Chunk's
// Text with placeholders and puts the real text in after rendering, so Chunk text never runs
// through the template engine and does not count toward maxRendered.
type PromptData struct {
	Question string // as asked
	Date     string // today, 2006-01-02
	Category string // the chosen Category's name; "" without one
	Context  string // the rules and the numbered context
	Chunks   []PromptChunk
}

type PromptChunk struct {
	N     int               // its [n] in the context
	Title string            // a collapsed Chunk's best-ranked Document's, as Meta
	Meta  map[string]string // by Metadata Field key, each value on one line
	Text  string            // with its Image markers
}

// maxRendered caps a rendered prompt, before the placeholders are replaced.
const maxRendered = 32 << 10

var errPromptTooLong = fmt.Errorf("it renders past %d KiB", maxRendered>>10)

// ParsePrompt parses an App's system prompt, a text/template whose missing map keys are empty
// and whose one function is default: {{ default "#" .Meta.link }} is "#" when the link is empty.
func ParsePrompt(text string) (*template.Template, error) {
	return template.New("system_prompt").Option("missingkey=zero").Funcs(template.FuncMap{
		"default": func(fallback, v any) any {
			if ok, _ := template.IsTrue(v); ok {
				return v
			}
			return fallback
		},
	}).Parse(text)
}

// RenderPrompt executes a parsed prompt, stopping with errPromptTooLong past maxRendered.
func RenderPrompt(t *template.Template, d PromptData) (string, error) {
	var out limited
	err := t.Execute(&out, d)
	return out.b.String(), err
}

// CheckPrompt parses the prompt and renders it on sample data of the real shape, so a misspelt
// field fails the save rather than every answer. It is "" for a good prompt, else an Admin's
// message: "line 3: …", or "it renders past 32 KiB".
func CheckPrompt(text string) string {
	t, err := ParsePrompt(text)
	if err == nil {
		_, err = RenderPrompt(t, PromptData{Question: "?", Date: "2006-01-02", Context: "context", Chunks: []PromptChunk{{N: 1, Title: "title", Meta: map[string]string{}, Text: "text"}}})
	}
	if err == nil {
		return ""
	}
	if errors.Is(err, errPromptTooLong) {
		return err.Error()
	}
	if s, ok := strings.CutPrefix(err.Error(), "template: system_prompt:"); ok {
		return "line " + s
	}
	return err.Error()
}

// limited is a buffer that fails a write past maxRendered, which stops the template there.
type limited struct{ b strings.Builder }

func (l *limited) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > maxRendered {
		return 0, errPromptTooLong
	}
	return l.b.Write(p)
}
