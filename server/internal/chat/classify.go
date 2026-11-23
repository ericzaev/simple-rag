package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/provider"
)

// Classification is how a question was classified: the Category it fits and the Standalone
// Question retrieval embeds. It is stored with the answer (messages.classification) for the
// trace and the logs; ListAppLogs reads its category, fixed_reply, time and usage keys.
type Classification struct {
	Category           *string              `json:"category"` // nil: none fit, an unknown one was named, or it failed
	Question           string               `json:"question"` // as the User asked it
	StandaloneQuestion string               `json:"standalone_question"`
	Failed             bool                 `json:"failed"`      // no usable reply: the no-Category behaviour applied
	FixedReply         bool                 `json:"fixed_reply"` // the App's no-Category reply was the answer
	Error              string               `json:"error,omitempty"`
	Time               time.Duration        `json:"time"` // in ns
	Usage              *provider.TokenUsage `json:"usage"`

	// outage: the Classification Model failed, rather than replied badly. An off-topic reply
	// would be wrong then, so all Knowledge Bases are searched instead of the no-Category reply.
	outage bool
}

// classificationReply is what the Classification Model must return. Ticket 15 adds the
// extracted Metadata filters here and in classificationSchema.
type classificationReply struct {
	Category           *string `json:"category"`
	StandaloneQuestion *string `json:"standalone_question"`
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
	c := &Classification{Question: question, StandaloneQuestion: question}
	msgs := classificationPrompt(cats, history, question, time.Now().In(s.tz))
	schema := classificationSchema(cats)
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
	if r.Category != nil {
		for i, cat := range cats {
			if strings.EqualFold(strings.TrimSpace(*r.Category), cat.Name) {
				c.Category = &cats[i].Name
				return c, &cats[i], nil
			}
		}
	}
	return c, nil, nil // an unknown Category is no Category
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
// the App's Category names or null.
func classificationSchema(cats []apps.Category) json.RawMessage {
	names := []any{}
	for _, c := range cats {
		names = append(names, c.Name)
	}
	b, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"category", "standalone_question"},
		"properties": map[string]any{
			"category":            map[string]any{"type": []string{"string", "null"}, "enum": append(names, nil)},
			"standalone_question": map[string]any{"type": "string"},
		},
	})
	return b
}

// classificationPrompt is the instructions with the Categories and today's date, then one user
// message with the Conversation so far and the question: as a transcript, so the model
// classifies it rather than answering it.
func classificationPrompt(cats []apps.Category, history []provider.Message, question string, now time.Time) []provider.Message {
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
