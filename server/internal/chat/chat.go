// Package chat runs the fixed answer pipeline (retrieve, then stream the chat Model's
// answer from that context) and keeps Conversations, their Messages, Feedback and the logs.
package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"rag-assistant/server/internal/apps"
	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/db"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

// Chunk is a retrieved Chunk with its number in the context, which the answer cites as [N].
type Chunk struct {
	N int `json:"n"`
	knowledge.Hit
}

// Turn is a question whose context is retrieved and stored, ready to be answered.
type Turn struct {
	ConversationID uuid.UUID
	MessageID      uuid.UUID // of the answer, saved by Answer
	Chunks         []Chunk   // as put into the context, best first
	RetrievalTime  time.Duration
	Classification *Classification // nil when Classification did not run

	s        *Service
	app      apps.App
	target   provider.Target
	question string
	history  []provider.Message // the Conversation's last Messages, oldest first
	reply    string             // the App's no-Category reply, given instead of an answer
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
	Feedback    *string // up or down; answers only
	CreatedAt   time.Time

	// How an answer was produced, for the logs.
	Classification *Classification
	Chunks         []Chunk // every retrieved Chunk, as put into the context
	Citations      []Chunk // the Chunks Content cites
	Usage          *provider.TokenUsage
	RetrievalTime  time.Duration
	GenerationTime time.Duration
}

type Conversation struct {
	ID        uuid.UUID
	AppID     uuid.UUID
	UserID    uuid.UUID
	UserEmail string // set by Log only
	Preview   bool
	CreatedAt time.Time
	Messages  []Message
}

// Summary is a Conversation in a list.
type Summary struct {
	ID            uuid.UUID
	AppID         uuid.UUID
	FirstQuestion string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// LogSummary is a Conversation in an App's logs.
type LogSummary struct {
	Summary
	UserID                   uuid.UUID
	UserEmail                string
	MessageCount             int
	FeedbackUp, FeedbackDown int
	NoContext                bool           // some answer is the not-found reply
	NoCategory               bool           // some answer is the App's no-Category reply
	RetriedWithoutFilters    bool           // some answer's retrieval was retried without its extracted filters
	Categories               []string       // the answers' Categories, each once, in order of first use
	TotalTokens              int            // the chat and Classification Models' reported usage
	Latency                  *time.Duration // mean Classification + retrieval + generation time of the answers; nil when none has timing
}

var ErrNotFound = errors.New("not found")

// ErrBadCursor means a page cursor is not one this package handed out.
var ErrBadCursor = errors.New("cursor is not a next_cursor from this list")

type Service struct {
	pool      *pgxpool.Pool
	q         *db.Queries
	apps      *apps.Service
	knowledge *knowledge.Service
	providers *provider.Service
	spoolDir  string // recorded questions wait here while they are transcribed
	logger    *slog.Logger
	tz        *time.Location // where "today" is, for Classification
}

// New takes the root of the files volume, where recorded questions are spooled, and clears
// out recordings a crash left there. tz is the zone of the current date Classification gets.
func New(pool *pgxpool.Pool, a *apps.Service, kn *knowledge.Service, providers *provider.Service, files string, logger *slog.Logger, tz *time.Location) (*Service, error) {
	s := &Service{
		pool: pool, q: db.New(pool), apps: a, knowledge: kn, providers: providers, spoolDir: filepath.Join(files, "tmp"),
		logger: logger, tz: tz,
	}
	if err := removeSpooled(s.spoolDir); err != nil {
		return nil, fmt.Errorf("removing leftover recordings: %w", err)
	}
	return s, nil
}

// StartPreview retrieves the context for an Admin's Preview question and stores the question
// in the Admin's Preview Conversation conv, or a new one when conv is uuid.Nil; continuing one
// sends its history as Start does. Nothing is stored when it fails.
func (s *Service) StartPreview(ctx context.Context, appID, userID, conv uuid.UUID, question string) (*Turn, error) {
	app, err := s.apps.Get(ctx, appID)
	if errors.Is(err, apps.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.start(ctx, app, userID, conv, true, question)
}

// Start is StartPreview for a User's chat: it continues the User's Conversation conv, sending
// its last history_window Messages along, or starts a new one when conv is uuid.Nil. Members
// can only chat with Published Apps. Anything else (unknown App, someone else's or a Preview
// Conversation) is ErrNotFound.
func (s *Service) Start(ctx context.Context, u auth.User, appID, conv uuid.UUID, question string) (*Turn, error) {
	app, err := s.visibleApp(ctx, u, appID)
	if err != nil {
		return nil, err
	}
	return s.start(ctx, app, u.ID, conv, false, question)
}

func (s *Service) start(ctx context.Context, app apps.App, userID, conv uuid.UUID, preview bool, question string) (*Turn, error) {
	_, target, err := s.providers.Resolve(ctx, app.ChatModelID)
	if err != nil {
		return nil, fmt.Errorf("resolving the chat model: %w", err)
	}
	t := &Turn{ConversationID: conv, s: s, app: app, target: target, question: question}
	if conv != uuid.Nil {
		c, err := s.q.GetConversation(ctx, db.GetConversationParams{ID: conv, UserID: userID})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (c.AppID != app.ID || c.Preview != preview) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("loading conversation: %w", err)
		}
		if t.history, err = s.history(ctx, conv, app.HistoryWindow); err != nil {
			return nil, err
		}
	}

	// Classification picks the Knowledge Bases to search and the text to embed; the chat Model
	// still gets the question as asked.
	cats := routable(app.Categories)
	cl, cat, err := s.classify(ctx, app, cats, t.history, question)
	if err != nil {
		return nil, err
	}
	t.Classification = cl
	kbIDs, query := app.KnowledgeBaseIDs, question
	switch {
	case cl == nil:
	case cat != nil:
		kbIDs, query = cat.KnowledgeBaseIDs, cl.StandaloneQuestion
	case len(cats) > 0 && app.NoCategoryReply != nil && !cl.outage:
		t.reply = *app.NoCategoryReply
		cl.Filters = nil // nothing is searched, so none was used
	default: // no Category fit, the App has none, or the Classification Model is down: search them all
		query = cl.StandaloneQuestion
	}
	if t.reply == "" {
		// The filter is the Category's static one AND the extracted one (AND enabled, which search
		// adds). Ticket 19 adds the API caller's filters to static: kept on the retry too.
		var static, extracted []knowledge.Condition
		if cl != nil {
			static, extracted = cl.StaticFilter, cl.Filters
		}
		started := time.Now()
		hits, err := s.knowledge.Retrieve(ctx, kbIDs, query, app.TopK, static, extracted)
		if err == nil && len(hits) == 0 && len(extracted) > 0 {
			// ponytail: the retry embeds the question again; pass the vectors along if that cost shows.
			cl.RetriedWithoutFilters = true
			s.logger.InfoContext(ctx, "nothing matched the extracted filters; retrying without them", "app_id", app.ID, "filters", extracted)
			hits, err = s.knowledge.Retrieve(ctx, kbIDs, query, app.TopK, static, nil)
		}
		if err != nil {
			return nil, err
		}
		t.RetrievalTime = time.Since(started)
		for i, h := range hits {
			t.Chunks = append(t.Chunks, Chunk{i + 1, h})
		}
	}

	// Messages sort by id, so the question's comes first and the answer's is fixed now, before
	// the next turn can start: an answer saved late (the client stopped it) keeps its place.
	questionID, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	if t.MessageID, err = uuid.NewV7(); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var err error
		if conv == uuid.Nil {
			t.ConversationID, err = q.CreateConversation(ctx, db.CreateConversationParams{AppID: app.ID, UserID: userID, Preview: preview})
		} else {
			err = q.TouchConversation(ctx, conv)
		}
		if err != nil {
			return fmt.Errorf("storing conversation: %w", err)
		}
		return q.CreateMessage(ctx, db.CreateMessageParams{ID: questionID, ConversationID: t.ConversationID, Role: "question", Content: question, Chunks: []byte("[]")})
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// history returns the question/answer pairs among the Conversation's last n Messages as chat
// turns, oldest first, strictly alternating user and assistant (chat templates such as vLLM's
// reject anything else). An answer cut off from its question by the window is left out, and so
// is a question whose answer is missing or empty. Answers lose their [n] markers: those
// numbered an earlier context, and the model would copy them.
func (s *Service) history(ctx context.Context, conv uuid.UUID, n int) ([]provider.Message, error) {
	if n == 0 {
		return nil, nil
	}
	rows, err := s.q.ListRecentMessages(ctx, db.ListRecentMessagesParams{ConversationID: conv, Lim: int32(n)})
	if err != nil {
		return nil, fmt.Errorf("loading history: %w", err)
	}
	slices.Reverse(rows)
	var out []provider.Message
	for i := 0; i+1 < len(rows); i++ {
		if rows[i].Role != "question" || rows[i+1].Role != "answer" {
			continue
		}
		if a := strings.TrimSpace(marker.ReplaceAllString(rows[i+1].Content, "")); a != "" {
			out = append(out, provider.Message{Role: "user", Content: rows[i].Content}, provider.Message{Role: "assistant", Content: a})
		}
		i++
	}
	return out, nil
}

// visibleApp is the App if u may chat with it (apps decides), else ErrNotFound.
func (s *Service) visibleApp(ctx context.Context, u auth.User, appID uuid.UUID) (apps.App, error) {
	app, err := s.apps.GetVisible(ctx, u, appID)
	if errors.Is(err, apps.ErrNotFound) {
		return apps.App{}, ErrNotFound
	}
	return app, err
}

// Answer streams the answer through onDelta. It may stop early: the context is cancelled
// (the client left, which also cancels the chat request), onDelta fails, or the chat Model
// fails. The error says why it stopped; the Answer, flagged Interrupted, is still valid.
// With no Chunks the App's not-found reply is the answer, and for a question that fits no
// Category the App's no-Category reply when it has one; neither makes a chat call.
// Save it with Save, however it ended.
func (t *Turn) Answer(ctx context.Context, onDelta func(string) error) (Answer, error) {
	var a Answer
	var err error
	if t.reply != "" {
		a = Answer{Text: t.reply}
		t.Classification.FixedReply = true // set here, not in start: an abandoned Turn never sent it
		err = onDelta(a.Text)
	} else if len(t.Chunks) == 0 {
		a = Answer{Text: t.app.NotFoundReply, NoContext: true}
		err = onDelta(a.Text)
	} else {
		var b strings.Builder
		f := markerFilter{allowed: map[uuid.UUID]bool{}}
		for _, c := range t.Chunks {
			for _, id := range c.ImageIDs {
				f.allowed[id] = true
			}
		}
		started := time.Now()
		a.Usage, err = provider.StreamChat(ctx, t.target, prompt(t.app.SystemPrompt, t.Chunks, t.history, t.question),
			provider.ChatParams{Temperature: &t.app.Temperature, MaxTokens: &t.app.MaxTokens},
			func(d string) error {
				if d = f.push(d); d == "" {
					return nil
				}
				if err := onDelta(d); err != nil {
					return err
				}
				b.WriteString(d) // only what reached the client is kept
				return nil
			})
		a.GenerationTime = time.Since(started)
		// Text that looked like the start of a marker and was not. When the answer stopped early
		// it was never sent, so it is not kept either: the saved answer is what the client got.
		if rest := f.flush(); rest != "" && err == nil {
			if err = onDelta(rest); err == nil {
				b.WriteString(rest)
			}
		}
		a.Text = b.String()
		a.Citations = cited(a.Text, t.Chunks)
	}
	a.Interrupted = err != nil && !a.NoContext && t.reply == ""
	return a, err
}

// Save stores the answer, even when ctx is what ended it.
func (t *Turn) Save(ctx context.Context, a Answer) error { return t.save(ctx, a, true) }

// Abandon stores an empty interrupted answer for a client that left before Answer ran, so no
// Conversation ends with a question alone. It has no timing, so it stays out of latency_ms.
func (t *Turn) Abandon(ctx context.Context) error {
	return t.save(ctx, Answer{Interrupted: true}, false)
}

func (t *Turn) save(ctx context.Context, a Answer, timed bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	chunks, err := json.Marshal(t.Chunks)
	if err != nil {
		return fmt.Errorf("encoding the retrieved chunks: %w", err)
	}
	if t.Chunks == nil {
		chunks = []byte("[]")
	}
	p := db.CreateMessageParams{
		ID: t.MessageID, ConversationID: t.ConversationID, Role: "answer", Content: a.Text,
		Interrupted: a.Interrupted, NoContext: a.NoContext, Chunks: chunks,
	}
	if t.Classification != nil {
		if p.Classification, err = json.Marshal(t.Classification); err != nil {
			return fmt.Errorf("encoding the classification: %w", err)
		}
	}
	if timed {
		p.RetrievalMs, p.GenerationMs = ptr(int32(t.RetrievalTime.Milliseconds())), ptr(int32(a.GenerationTime.Milliseconds()))
	}
	if u := a.Usage; u != nil {
		p.PromptTokens, p.CompletionTokens, p.TotalTokens = ptr(int32(u.PromptTokens)), ptr(int32(u.CompletionTokens)), ptr(int32(u.TotalTokens))
	}
	if err := t.s.q.CreateMessage(ctx, p); err != nil {
		return fmt.Errorf("saving the answer: %w", err)
	}
	return nil
}

// Conversation returns one of u's Conversations with its Messages, oldest first. A Member's
// Conversation with an App that is no longer Published is ErrNotFound.
func (s *Service) Conversation(ctx context.Context, u auth.User, id uuid.UUID) (Conversation, error) {
	c, err := s.q.GetConversation(ctx, db.GetConversationParams{ID: id, UserID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, fmt.Errorf("loading conversation: %w", err)
	}
	if _, err := s.visibleApp(ctx, u, c.AppID); err != nil {
		return Conversation{}, err
	}
	out := Conversation{ID: c.ID, AppID: c.AppID, UserID: u.ID, Preview: c.Preview, CreatedAt: c.CreatedAt}
	out.Messages, err = s.messages(ctx, id)
	return out, err
}

// Conversations lists u's own Conversations with an App, most recently active first, Previews
// left out. cursor is "" or a next cursor this returned; next is "" on the last page.
func (s *Service) Conversations(ctx context.Context, u auth.User, appID uuid.UUID, cursor string, limit int) (_ []Summary, next string, _ error) {
	if _, err := s.visibleApp(ctx, u, appID); err != nil {
		return nil, "", err
	}
	at, id, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = min(max(limit, 1), 200)
	rows, err := s.q.ListUserConversations(ctx, db.ListUserConversationsParams{UserID: u.ID, AppID: appID, CursorAt: at, CursorID: id, Lim: int32(limit + 1)})
	if err != nil {
		return nil, "", fmt.Errorf("listing conversations: %w", err)
	}
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].UpdatedAt, rows[limit-1].ID)
	}
	out := make([]Summary, len(rows))
	for i, r := range rows {
		out[i] = Summary{r.ID, r.AppID, r.FirstQuestion, r.CreatedAt, r.UpdatedAt}
	}
	return out, next, nil
}

// SetFeedback rates one of u's answer Messages up or down, replacing any earlier rating.
// Preview answers, and a Member's answers from an App no longer Published, are ErrNotFound.
func (s *Service) SetFeedback(ctx context.Context, u auth.User, messageID uuid.UUID, rating string) error {
	appID, err := s.q.GetRateableAnswerApp(ctx, db.GetRateableAnswerAppParams{ID: messageID, UserID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("loading the answer: %w", err)
	}
	if _, err := s.visibleApp(ctx, u, appID); err != nil {
		return err
	}
	if err := s.q.SetFeedback(ctx, db.SetFeedbackParams{ID: messageID, Feedback: &rating}); err != nil {
		return fmt.Errorf("saving feedback: %w", err)
	}
	return nil
}

// Logs lists every User's Conversations with an App, most recently active first, Previews
// left out. Cursors work as in Conversations.
func (s *Service) Logs(ctx context.Context, appID uuid.UUID, cursor string, limit int) (_ []LogSummary, next string, _ error) {
	if _, err := s.apps.Get(ctx, appID); errors.Is(err, apps.ErrNotFound) {
		return nil, "", ErrNotFound
	} else if err != nil {
		return nil, "", err
	}
	at, id, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = min(max(limit, 1), 200)
	rows, err := s.q.ListAppLogs(ctx, db.ListAppLogsParams{AppID: appID, CursorAt: at, CursorID: id, Lim: int32(limit + 1)})
	if err != nil {
		return nil, "", fmt.Errorf("listing logs: %w", err)
	}
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].UpdatedAt, rows[limit-1].ID)
	}
	out := make([]LogSummary, len(rows))
	for i, r := range rows {
		out[i] = LogSummary{
			Summary: Summary{r.ID, appID, r.FirstQuestion, r.CreatedAt, r.UpdatedAt}, UserID: r.UserID, UserEmail: r.UserEmail,
			MessageCount: int(r.MessageCount), FeedbackUp: int(r.FeedbackUp), FeedbackDown: int(r.FeedbackDown),
			NoContext: r.NoContext, NoCategory: r.NoCategory, RetriedWithoutFilters: r.RetriedWithoutFilters, Categories: r.Categories, TotalTokens: int(r.TotalTokens),
		}
		if r.TimedAnswers > 0 {
			out[i].Latency = ptr(time.Duration(r.TotalMs/r.TimedAnswers) * time.Millisecond)
		}
	}
	return out, next, nil
}

// encodeCursor makes the opaque cursor of a list ordered by (updated_at, id) DESC.
func encodeCursor(at time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + " " + id.String()))
}

// decodeCursor reverses encodeCursor; "" is the first page (nil, nil).
func decodeCursor(c string) (*time.Time, *uuid.UUID, error) {
	if c == "" {
		return nil, nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return nil, nil, ErrBadCursor
	}
	ts, rawID, ok := strings.Cut(string(b), " ")
	at, terr := time.Parse(time.RFC3339Nano, ts)
	id, ierr := uuid.Parse(rawID)
	if !ok || terr != nil || ierr != nil {
		return nil, nil, ErrBadCursor
	}
	return &at, &id, nil
}

// Log returns any User's Conversation from the logs; a Preview Conversation is ErrNotFound.
func (s *Service) Log(ctx context.Context, id uuid.UUID) (Conversation, error) {
	c, err := s.q.GetLogConversation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, fmt.Errorf("loading conversation: %w", err)
	}
	out := Conversation{ID: c.ID, AppID: c.AppID, UserID: c.UserID, UserEmail: c.UserEmail, CreatedAt: c.CreatedAt}
	out.Messages, err = s.messages(ctx, id)
	return out, err
}

func (s *Service) messages(ctx context.Context, conv uuid.UUID) ([]Message, error) {
	rows, err := s.q.ListMessages(ctx, conv)
	if err != nil {
		return nil, fmt.Errorf("listing messages: %w", err)
	}
	out := make([]Message, len(rows))
	for i, r := range rows {
		m := Message{
			ID: r.ID, Role: r.Role, Content: r.Content, Interrupted: r.Interrupted, NoContext: r.NoContext, Feedback: r.Feedback,
			CreatedAt: r.CreatedAt, RetrievalTime: time.Duration(deref(r.RetrievalMs)) * time.Millisecond,
			GenerationTime: time.Duration(deref(r.GenerationMs)) * time.Millisecond, Citations: []Chunk{},
		}
		if err := json.Unmarshal(r.Chunks, &m.Chunks); err != nil {
			return nil, fmt.Errorf("decoding the chunks of message %s: %w", r.ID, err)
		}
		if r.Classification != nil {
			if err := json.Unmarshal(r.Classification, &m.Classification); err != nil {
				return nil, fmt.Errorf("decoding the classification of message %s: %w", r.ID, err)
			}
		}
		if r.Role == "answer" {
			m.Citations = cited(r.Content, m.Chunks)
		}
		if r.TotalTokens != nil {
			m.Usage = &provider.TokenUsage{PromptTokens: int(deref(r.PromptTokens)), CompletionTokens: int(deref(r.CompletionTokens)), TotalTokens: int(*r.TotalTokens)}
		}
		out[i] = m
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

// rules are always added after the App's own prompt.
const rules = `Rules:
- Answer only from the context below. Do not use outside knowledge.
- Cite the context entries you used as [n], with their numbers, e.g. [1] or [1, 3].
- If the context does not contain the answer, say so plainly.
- Images in the context appear as markers like ![](image:<id>). When an image shows what the answer is about, copy its marker exactly, on its own line, where it belongs in the answer. Never make up or change a marker.
- Never count, total or otherwise aggregate across documents: you see only a few fragments, so such a number would be wrong. If asked to, say that you cannot.
- Answer in the language of the question.`

// prompt is the system message with the context, then the history, then the question.
func prompt(systemPrompt string, chunks []Chunk, history []provider.Message, question string) []provider.Message {
	var b strings.Builder
	if systemPrompt != "" {
		b.WriteString(systemPrompt + "\n\n")
	}
	b.WriteString(rules + "\n\nContext:\n")
	for _, c := range chunks {
		if docs, total := c.AllDocuments(); total == 1 {
			fmt.Fprintf(&b, "\n[%d] %s\n", c.N, knowledge.FormatValue(docs[0].DocumentTitle))
			if m := metadataLine(docs[0].Metadata); m != "" {
				b.WriteString(m + "\n")
			}
		} else { // a collapsed Chunk: each Document it is in on its own line, then the text
			fmt.Fprintf(&b, "\n[%d] Documents:\n", c.N)
			for _, d := range docs {
				b.WriteString("- «" + knowledge.FormatValue(d.DocumentTitle) + "»")
				if m := metadataLine(d.Metadata); m != "" {
					b.WriteString(" — " + m)
				}
				b.WriteString("\n")
			}
			if more := total - len(docs); more > 0 {
				fmt.Fprintf(&b, "- and %d more\n", more)
			}
		}
		b.WriteString(c.Text + "\n")
	}
	msgs := append([]provider.Message{{Role: "system", Content: b.String()}}, history...)
	return append(msgs, provider.Message{Role: "user", Content: question})
}

// metadataLine is a Document's Metadata on one line, as the chat Model reads it.
func metadataLine(ms []knowledge.MetadataValue) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = knowledge.FormatValue(m.Label) + ": " + knowledge.FormatValue(m.Value)
	}
	return strings.Join(parts, "; ")
}

var (
	citation = regexp.MustCompile(`\[(\d+(?:\s*,\s*\d+)*)\]`)
	marker   = regexp.MustCompile(`\s*\[\d+(?:\s*,\s*\d+)*\]`) // a citation with the space before it
)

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
