package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

// Classification is how a question was classified: the Category it fits, the Metadata filter it
// names and the Standalone Question retrieval embeds. It is stored with the answer
// (messages.classification) for the trace and the logs; ListAppLogs reads its category,
// fixed_reply, retried_without_filters, time and usage keys.
type Classification struct {
	Category           *string              `json:"category"` // nil: none fit, an unknown one was named, or it failed
	Question           string               `json:"question"` // as the User asked it
	StandaloneQuestion string               `json:"standalone_question"`
	Failed             bool                 `json:"failed"`      // no usable reply: the no-Category behaviour applied
	FixedReply         bool                 `json:"fixed_reply"` // the App's no-Category reply was the answer
	Error              string               `json:"error,omitempty"`
	Time               time.Duration        `json:"time"` // in ns
	Usage              *provider.TokenUsage `json:"usage"`
	// StaticFilter is the Category's static Metadata filter when asked; Filters the one extracted
	// from the question, its invalid conditions dropped. Retrieval used both.
	StaticFilter []knowledge.Condition `json:"static_filter"`
	Filters      []knowledge.Condition `json:"filters"`
	// RetriedWithoutFilters: nothing matched Filters, so retrieval ran again with StaticFilter only.
	RetriedWithoutFilters bool `json:"retried_without_filters"`

	// outage: the Classification Model failed, rather than replied badly. An off-topic reply
	// would be wrong then, so all Knowledge Bases are searched instead of the no-Category reply.
	outage bool
}

// classificationReply is what the Classification Model must return.
type classificationReply struct {
	Category           *string `json:"category"`
	StandaloneQuestion *string `json:"standalone_question"`
	// Filters are checked after parsing, condition by condition: a malformed list is no filter
	// rather than a failed Classification.
	Filters json.RawMessage `json:"filters"`
}

// routable are the Categories Classification may pick: those with a Knowledge Base left (deleting
// a Knowledge Base can empty one).
func routable(cats []apps.Category) []apps.Category {
	return slices.DeleteFunc(slices.Clone(cats), func(c apps.Category) bool { return len(c.KnowledgeBaseIDs) == 0 })
}

// classify runs Classification over cats when there are any or the Conversation has history,
// and returns nil otherwise. A reply that is not the expected JSON is asked for once more; when
// it still is not, or the Classification Model fails, the result is Failed (and logged) rather
// than an error, so the question is still answered. Only a cancelled ctx (or an unresolvable
// Model) is an error.
func (s *Service) classify(ctx context.Context, app apps.App, cats []apps.Category, history []provider.Message, question string) (*Classification, *apps.Category, error) {
	if len(cats) == 0 && len(history) == 0 {
		return nil, nil, nil
	}
	_, target, err := s.providers.Resolve(ctx, app.ClassifierID())
	if err != nil {
		return nil, nil, fmt.Errorf("resolving the classification model: %w", err)
	}
	// The fields of every Knowledge Base the question may search: the Category is not known yet.
	fields, err := s.knowledge.FieldsOf(ctx, app.KnowledgeBaseIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("loading metadata fields: %w", err)
	}
	c := &Classification{Question: question, StandaloneQuestion: question}
	msgs := classificationPrompt(cats, fields, history, question, time.Now().In(s.tz))
	schema := classificationSchema(cats, fields)
	started := time.Now()
	var r classificationReply
	for range 2 {
		raw, usage, err := provider.ChatJSON(ctx, target, msgs, "classification", schema)
		c.Usage = addUsage(c.Usage, usage)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err == nil {
			err = r.parse(raw)
		}
		c.Error = ""
		if err == nil {
			break
		}
		c.Error = err.Error()
		if _, c.outage = errors.AsType[*provider.UpstreamError](err); c.outage {
			break // the provider failed; asking again would not fix the reply
		}
	}
	c.Time = time.Since(started)
	if c.Failed = c.Error != ""; c.Failed {
		s.logger.WarnContext(ctx, "classification failed; the no-Category behaviour applies", "app_id", app.ID, "outage", c.outage, "err", c.Error)
		return c, nil, nil
	}
	if q := strings.TrimSpace(*r.StandaloneQuestion); q != "" {
		c.StandaloneQuestion = q
	}
	var cat *apps.Category // an unknown Category is no Category
	if r.Category != nil {
		for i := range cats {
			if strings.EqualFold(strings.TrimSpace(*r.Category), cats[i].Name) {
				cat, c.Category, c.StaticFilter = &cats[i], &cats[i].Name, cats[i].Filter
				break
			}
		}
	}
	// The extracted filter keeps the conditions valid for the Knowledge Bases to be searched.
	if cat != nil {
		fields = knowledge.FieldsIn(fields, cat.KnowledgeBaseIDs)
		s.warnInvalidStatic(ctx, app, *cat, fields)
	}
	var extracted []knowledge.Condition
	if len(r.Filters) > 0 {
		if err := json.Unmarshal(r.Filters, &extracted); err != nil {
			extracted = nil // a partly decoded list is no filter either
			s.logger.InfoContext(ctx, "classification: malformed filters ignored", "app_id", app.ID, "err", err)
		}
	}
	var dropped []knowledge.FieldError
	if c.Filters, dropped = knowledge.CheckFilter(fields, extracted); len(dropped) > 0 {
		s.logger.InfoContext(ctx, "classification: invalid filter conditions dropped", "app_id", app.ID, "dropped", dropped)
	}
	return c, cat, nil
}

// warnInvalidStatic logs the Category's static conditions that no longer fit a field of one of
// its Knowledge Bases (fields are theirs): retrieval skips them there. Schema changes that would
// cause this are refused, so it means a bug or a hand edit.
func (s *Service) warnInvalidStatic(ctx context.Context, app apps.App, cat apps.Category, fields []knowledge.Field) {
	for _, kb := range cat.KnowledgeBaseIDs {
		_, errs := knowledge.CheckFilter(knowledge.FieldsIn(fields, []uuid.UUID{kb}), cat.Filter)
		for _, e := range errs {
			if e.Code == "unknown_field" { // a field this Knowledge Base does not have: skipped by design
				continue
			}
			i, _, _ := strings.Cut(e.Field, ".")
			n, _ := strconv.Atoi(i)
			s.logger.WarnContext(ctx, "a Category's static filter condition no longer fits its field; skipped", "app_id", app.ID,
				"category", cat.Name, "kb_id", kb, "field", cat.Filter[n].Field, "err", e.Message)
		}
	}
}

// parse validates a reply: standalone_question must be a string, category a string or null.
func (r *classificationReply) parse(raw json.RawMessage) error {
	*r = classificationReply{}
	if err := json.Unmarshal(raw, r); err != nil {
		return fmt.Errorf("the reply does not match the schema: %w", err)
	}
	if r.StandaloneQuestion == nil {
		return errors.New("the reply has no standalone_question")
	}
	return nil
}

func addUsage(sum, u *provider.TokenUsage) *provider.TokenUsage {
	if u == nil {
		return sum
	}
	if sum == nil {
		return u
	}
	return &provider.TokenUsage{
		PromptTokens: sum.PromptTokens + u.PromptTokens, CompletionTokens: sum.CompletionTokens + u.CompletionTokens,
		TotalTokens: sum.TotalTokens + u.TotalTokens,
	}
}

// classificationSchema is the strict JSON Schema of classificationReply; category is one of
// the App's Category names or null, and a filter's field one of fields' keys (no filters
// without fields).
func classificationSchema(cats []apps.Category, fields []knowledge.Field) json.RawMessage {
	names := []any{}
	for _, c := range cats {
		names = append(names, c.Name)
	}
	required := []string{"category", "standalone_question"}
	props := map[string]any{
		"category":            map[string]any{"type": []string{"string", "null"}, "enum": append(names, nil)},
		"standalone_question": map[string]any{"type": "string"},
	}
	if keys := fieldKeys(fields); len(keys) > 0 {
		required = append(required, "filters")
		props["filters"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"field", "op", "value"},
			"properties": map[string]any{
				"field": map[string]any{"type": "string", "enum": keys},
				"op":    map[string]any{"type": "string", "enum": knowledge.AllFilterOps},
				"value": map[string]any{"anyOf": []any{map[string]string{"type": "string"}, map[string]string{"type": "number"}, map[string]string{"type": "boolean"}}},
			},
		}}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props})
	return b
}

// fieldKeys are the distinct keys of fields, in order.
func fieldKeys(fields []knowledge.Field) []string {
	var keys []string
	for _, f := range fields {
		if !slices.Contains(keys, f.Key) {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// classificationPrompt is the instructions with the Categories and today's date, then one user
// message with the Conversation so far and the question: as a transcript, so the model
// classifies it rather than answering it.
func classificationPrompt(cats []apps.Category, fields []knowledge.Field, history []provider.Message, question string, now time.Time) []provider.Message {
	var b strings.Builder
	b.WriteString("You prepare a user's question for a document search. Do not answer it.\n")
	fmt.Fprintf(&b, "Today's date is %s.\n\n", now.Format("2006-01-02"))
	if len(cats) > 0 {
		b.WriteString("Categories:\n")
		for _, c := range cats {
			fmt.Fprintf(&b, "- %s", oneLine(c.Name))
			if c.Description != "" {
				b.WriteString(": " + oneLine(c.Description))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(`Reply with a JSON object:
- "category": the name of the one Category the question belongs to, exactly as written above, or null when none fits.
- "standalone_question": the question rewritten so that it can be understood without the conversation: replace "it", "that", "and for 2023?" and the like with what they refer to, and keep every name, number and date. Write it in the language of the question. If the question already stands alone, repeat it unchanged.`)
	if len(fields) > 0 {
		b.WriteString(`
- "filters": the document metadata the question (with the conversation) restricts the search to, as a list of {"field", "op", "value"} conditions that must all hold. Use only the fields below and the operators of their type. Add a condition only for a value the question clearly states; when unsure, leave it out, and give [] when there is none. Give text values in the nominative case, singular, as a name is written on its own (e.g. "Ромашка", not "Ромашкой"). Give dates as YYYY-MM-DD; a period such as "for 2024" is two conditions: gte 2024-01-01 and lt 2025-01-01. For a select field give an option key.

Metadata fields:
`)
		seen := map[string]bool{}
		for _, f := range fields {
			if seen[f.Key] { // the same key in several Knowledge Bases: listed once
				continue
			}
			seen[f.Key] = true
			fmt.Fprintf(&b, "- %s (%s): %s, operators %s", f.Key, oneLine(f.Label), f.Type, strings.Join(knowledge.FilterOps(f.Type), ", "))
			if len(f.Options) > 0 {
				opts := make([]string, len(f.Options))
				for i, o := range f.Options {
					opts[i] = o.Key + " (" + oneLine(o.Label) + ")"
				}
				b.WriteString("; options: " + strings.Join(opts, ", "))
			}
			b.WriteString("\n")
		}
	}

	var u strings.Builder
	if len(history) > 0 {
		u.WriteString("Conversation so far:\n")
		for _, m := range history {
			who := "User"
			if m.Role == "assistant" {
				who = "Assistant"
			}
			fmt.Fprintf(&u, "%s: %s\n", who, oneLine(m.Content))
		}
		u.WriteString("\n")
	}
	u.WriteString("Question: " + oneLine(question))
	return []provider.Message{{Role: "system", Content: b.String()}, {Role: "user", Content: u.String()}}
}

// oneLine collapses whitespace, so each transcript line is one Message.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
