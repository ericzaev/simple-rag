package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/provider"
)

// Suggestions are the Suggested Questions offered under an answer, and how the call that wrote
// them went. They are stored with the answer (messages.suggestions); ListAppLogs reads its time and
// usage keys.
type Suggestions struct {
	Questions []string             `json:"questions"` // 0 to maxSuggestions, checked
	Failed    bool                 `json:"failed"`    // no usable reply: none are offered
	Error     string               `json:"error,omitempty"`
	Time      time.Duration        `json:"time"` // in ns
	Usage     *provider.TokenUsage `json:"usage"`
}

const (
	maxSuggestions     = 3
	maxSuggestionRunes = 200 // a Suggested Question fits a button
	// suggestTimeout bounds the call, which no longer has the client's request to end it.
	suggestTimeout = 30 * time.Second
)

var suggestionsSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["questions"],` +
	`"properties":{"questions":{"type":"array","items":{"type":"string"}}}}`)

// Suggest asks for Suggested Questions after a, the Turn's saved and sent answer, and stores them
// on its Message. It returns nil when none are asked for: the App has them off, or a is a fixed
// reply or stopped early. ctx ending does not stop it: a User who asks the next question or
// reloads meanwhile still finds them on the answer, and the call's tokens in the logs. A failed
// call is recorded as Failed rather than returned; the error is only about storing the result.
func (t *Turn) Suggest(ctx context.Context, a Answer) (*Suggestions, error) {
	if !t.app.SuggestedQuestions || a.Interrupted || a.NoContext || t.reply != "" {
		return nil, nil
	}
	ctx = context.WithoutCancel(ctx)
	call, cancel := context.WithTimeout(ctx, suggestTimeout)
	s := t.suggest(call, a.saved)
	cancel()
	b, err := json.Marshal(s)
	if err != nil {
		return s, fmt.Errorf("encoding the suggested questions: %w", err)
	}
	ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := t.s.q.SetMessageSuggestions(ctx, db.SetMessageSuggestionsParams{ID: t.MessageID, Suggestions: b}); err != nil {
		return s, fmt.Errorf("saving the suggested questions: %w", err)
	}
	return s, nil
}

// suggest makes the one call to the Classification Model, its reply checked rather than retried.
// The question is the Standalone Question when Classification wrote one, so a follow-up's
// Suggested Questions know what it is about.
func (t *Turn) suggest(ctx context.Context, answer string) *Suggestions {
	question := t.question
	if c := t.Classification; c != nil && c.StandaloneQuestion != "" {
		question = c.StandaloneQuestion
	}
	s := &Suggestions{Questions: []string{}}
	started := time.Now()
	err := func() error {
		_, target, err := t.s.providers.Resolve(ctx, t.app.ClassifierID())
		if err != nil {
			return fmt.Errorf("resolving the classification model: %w", err)
		}
		raw, usage, err := provider.ChatJSON(ctx, target, suggestionsPrompt(t.Chunks, question, answer), "suggested_questions", suggestionsSchema)
		s.Usage = usage
		if err != nil {
			return err
		}
		var r struct {
			Questions []string `json:"questions"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("the reply does not match the schema: %w", err)
		}
		if r.Questions == nil {
			return errors.New("the reply has no questions")
		}
		s.Questions = checkSuggestions(r.Questions, t.question, question)
		return nil
	}()
	s.Time = time.Since(started)
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("no reply within %s", suggestTimeout)
	}
	if err != nil {
		s.Failed, s.Error = true, err.Error()
		t.s.logger.WarnContext(ctx, "suggested questions failed; none are offered", "app_id", t.app.ID, "err", err)
	}
	return s
}

var listMarker = regexp.MustCompile(`^(?:\d+[.)]|[-*•])\s+`)

// quotePairs are the quotes a Suggested Question may come wrapped in, opening to closing.
var quotePairs = map[rune]rune{'"': '"', '\'': '\'', '«': '»', '“': '”', '„': '“'}

// checkSuggestions keeps the first maxSuggestions of qs, each cleaned to one line without a list
// marker, surrounding quotes or citations. It drops blank ones, ones with an Image marker, ones
// over maxSuggestionRunes, and repeats of an earlier one or of a question asked, ignoring case,
// spacing and trailing punctuation.
func checkSuggestions(qs []string, asked ...string) []string {
	seen := map[string]bool{}
	for _, q := range asked {
		seen[repeatKey(q)] = true
	}
	out := []string{}
	for _, q := range qs {
		q = listMarker.ReplaceAllString(oneLine(marker.ReplaceAllString(q, "")), "")
		q = listMarker.ReplaceAllString(unquote(q), "") // "1. …" in quotes
		k := repeatKey(q)
		if k == "" || answerMarker.MatchString(q) || utf8.RuneCountInString(q) > maxSuggestionRunes || seen[k] {
			continue
		}
		seen[k] = true
		if out = append(out, q); len(out) == maxSuggestions {
			break
		}
	}
	return out
}

// unquote strips one pair of quotes around q, unless the same quotes also appear inside, as in
// «Аванс» или «постоплата».
func unquote(q string) string {
	r := []rune(q)
	if len(r) < 2 {
		return q
	}
	closing, ok := quotePairs[r[0]]
	inner := string(r[1 : len(r)-1])
	if !ok || r[len(r)-1] != closing || strings.ContainsRune(inner, r[0]) || strings.ContainsRune(inner, closing) {
		return q
	}
	return strings.TrimSpace(inner)
}

// repeatKey is what two questions share when one repeats the other.
func repeatKey(q string) string {
	return strings.TrimRightFunc(strings.ToLower(oneLine(q)), func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSpace(r) })
}

// suggestionsPrompt is the instructions with the retrieved Chunks, then the question and the
// answer, without citation and Image markers.
func suggestionsPrompt(chunks []Chunk, question, answer string) []provider.Message {
	var b strings.Builder
	fmt.Fprintf(&b, `You suggest follow-up questions the user may ask next, after the answer below. Do not answer them.
Reply with a JSON object: "questions", a list of at most %d short questions, each one line. Each must be answerable from the context below and ask about something the answer did not cover; never repeat the question. Write them in the language of the question, as the user would type them. Give [] when the context offers nothing more.

Context:
`, maxSuggestions)
	for _, c := range chunks {
		b.WriteString("\n" + strings.TrimSpace(answerMarker.ReplaceAllString(c.Text, "")) + "\n")
	}
	answer = strings.TrimSpace(answerMarker.ReplaceAllString(marker.ReplaceAllString(answer, ""), ""))
	return []provider.Message{{Role: "system", Content: b.String()}, {Role: "user", Content: "Question: " + question + "\n\nAnswer: " + answer}}
}
