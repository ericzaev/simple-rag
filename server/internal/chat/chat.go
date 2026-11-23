// Package chat runs the fixed answer pipeline (retrieve, then stream the chat Model's
// answer from that context) and keeps Conversations and their Messages.
package chat

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

// Chunk is a retrieved Chunk with its number in the context, which the answer cites as [N].
type Chunk struct {
	N int
	knowledge.Hit
}

// Turn is a question whose context is retrieved and stored, ready to be answered.
type Turn struct {
	ConversationID uuid.UUID
	MessageID      uuid.UUID // of the answer, saved by Answer
	Chunks         []Chunk   // as put into the context, best first
	RetrievalTime  time.Duration

	s        *Service
	app      apps.App
	target   provider.Target
	question string
}

// Answer is how a Turn ended.
type Answer struct {
	Text           string
	Citations      []Chunk              // the Chunks the text cites, in order of first citation
	Usage          *provider.TokenUsage // nil unless the chat Model streams usage
	NoContext      bool                 // the App's not-found reply, without a chat call
	Interrupted    bool                 // Text is partial
	GenerationTime time.Duration
}

type Message struct {
	ID          uuid.UUID
	Role        string // question or answer
	Content     string
	Interrupted bool
	NoContext   bool
	CreatedAt   time.Time
}

type Conversation struct {
	ID        uuid.UUID
	AppID     uuid.UUID
	Preview   bool
	CreatedAt time.Time
	Messages  []Message
}

var ErrNotFound = errors.New("not found")

type Service struct {
	pool      *pgxpool.Pool
	q         *db.Queries
	apps      *apps.Service
	knowledge *knowledge.Service
	providers *provider.Service
}

func New(pool *pgxpool.Pool, a *apps.Service, kn *knowledge.Service, providers *provider.Service) *Service {
	return &Service{pool: pool, q: db.New(pool), apps: a, knowledge: kn, providers: providers}
}

// StartPreview retrieves the context for an Admin's Preview question and stores the
// question in a new Preview Conversation. Nothing is stored when it fails.
func (s *Service) StartPreview(ctx context.Context, appID, userID uuid.UUID, question string) (*Turn, error) {
	app, err := s.apps.Get(ctx, appID)
	if errors.Is(err, apps.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_, target, err := s.providers.Resolve(ctx, app.ChatModelID)
	if err != nil {
		return nil, fmt.Errorf("resolving the chat model: %w", err)
	}

	started := time.Now()
	hits, err := s.knowledge.Retrieve(ctx, app.KnowledgeBaseIDs, question, app.TopK)
	if err != nil {
		return nil, err
	}
	t := &Turn{RetrievalTime: time.Since(started), s: s, app: app, target: target, question: question}
	for i, h := range hits {
		t.Chunks = append(t.Chunks, Chunk{i + 1, h})
	}

	if t.MessageID, err = uuid.NewV7(); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var err error
		if t.ConversationID, err = q.CreateConversation(ctx, db.CreateConversationParams{AppID: appID, UserID: userID, Preview: true}); err != nil {
			return fmt.Errorf("creating conversation: %w", err)
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		return q.CreateMessage(ctx, db.CreateMessageParams{ID: id, ConversationID: t.ConversationID, Role: "question", Content: question})
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Answer streams the answer through onDelta. It may stop early: the context is cancelled
// (the client left, which also cancels the chat request), onDelta fails, or the chat Model
// fails. The error says why it stopped; the Answer, flagged Interrupted, is still valid.
// With no Chunks the App's not-found reply is the answer and no chat call is made.
// Save it with Save, however it ended.
func (t *Turn) Answer(ctx context.Context, onDelta func(string) error) (Answer, error) {
	var a Answer
	var err error
	if len(t.Chunks) == 0 {
		a = Answer{Text: t.app.NotFoundReply, NoContext: true}
		err = onDelta(a.Text)
	} else {
		var b strings.Builder
		started := time.Now()
		a.Usage, err = provider.StreamChat(ctx, t.target, prompt(t.app.SystemPrompt, t.Chunks, t.question),
			provider.ChatParams{Temperature: &t.app.Temperature, MaxTokens: &t.app.MaxTokens},
			func(d string) error { b.WriteString(d); return onDelta(d) })
		a.GenerationTime = time.Since(started)
		a.Text = b.String()
		a.Citations = cited(a.Text, t.Chunks)
	}
	a.Interrupted = err != nil && !a.NoContext
	return a, err
}

// Save stores the answer, even when ctx is what ended it. A client that left before
// Answer gets an empty Answer{Interrupted: true}, so no Conversation ends with a question alone.
func (t *Turn) Save(ctx context.Context, a Answer) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := t.s.q.CreateMessage(ctx, db.CreateMessageParams{
		ID: t.MessageID, ConversationID: t.ConversationID, Role: "answer", Content: a.Text,
		Interrupted: a.Interrupted, NoContext: a.NoContext,
	})
	if err != nil {
		return fmt.Errorf("saving the answer: %w", err)
	}
	return nil
}

// Conversation returns one of the User's Conversations with its Messages, oldest first.
func (s *Service) Conversation(ctx context.Context, id, userID uuid.UUID) (Conversation, error) {
	c, err := s.q.GetConversation(ctx, db.GetConversationParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, fmt.Errorf("loading conversation: %w", err)
	}
	rows, err := s.q.ListMessages(ctx, id)
	if err != nil {
		return Conversation{}, fmt.Errorf("listing messages: %w", err)
	}
	out := Conversation{ID: c.ID, AppID: c.AppID, Preview: c.Preview, CreatedAt: c.CreatedAt, Messages: make([]Message, len(rows))}
	for i, r := range rows {
		out.Messages[i] = Message{r.ID, r.Role, r.Content, r.Interrupted, r.NoContext, r.CreatedAt}
	}
	return out, nil
}

// rules are always added after the App's own prompt.
const rules = `Rules:
- Answer only from the context below. Do not use outside knowledge.
- Cite the context entries you used as [n], with their numbers, e.g. [1] or [1, 3].
- If the context does not contain the answer, say so plainly.
- Never count, total or otherwise aggregate across documents: you see only a few fragments, so such a number would be wrong. If asked to, say that you cannot.
- Answer in the language of the question.`

func prompt(systemPrompt string, chunks []Chunk, question string) []provider.Message {
	var b strings.Builder
	if systemPrompt != "" {
		b.WriteString(systemPrompt + "\n\n")
	}
	b.WriteString(rules + "\n\nContext:\n")
	for _, c := range chunks {
		fmt.Fprintf(&b, "\n[%d] %s\n%s\n", c.N, c.DocumentTitle, c.Text)
	}
	return []provider.Message{{Role: "system", Content: b.String()}, {Role: "user", Content: question}}
}

var citation = regexp.MustCompile(`\[(\d+(?:\s*,\s*\d+)*)\]`)

// cited returns the Chunks the answer cites as [n] or [n, m], in order of first citation.
func cited(answer string, chunks []Chunk) []Chunk {
	out := []Chunk{}
	seen := map[int]bool{}
	for _, m := range citation.FindAllStringSubmatch(answer, -1) {
		for _, s := range strings.Split(m[1], ",") {
			n, _ := strconv.Atoi(strings.TrimSpace(s))
			if n >= 1 && n <= len(chunks) && !seen[n] {
				seen[n] = true
				out = append(out, chunks[n-1])
			}
		}
	}
	return out
}
