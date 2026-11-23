package chat

import (
	"context"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/knowledge"
)

// Image opens an Image of a Knowledge Base u may see through Apps (apps decides): for a
// Member those of Published Apps, the only Images their answers and citations can show.
// Anything else is knowledge.ErrNotFound.
func (s *Service) Image(ctx context.Context, u auth.User, id uuid.UUID) (knowledge.ImageFile, error) {
	kbIDs, all, err := s.apps.VisibleKnowledgeBaseIDs(ctx, u)
	if err != nil {
		return knowledge.ImageFile{}, err
	}
	if all {
		kbIDs = nil // any Knowledge Base
	}
	return s.knowledge.Image(ctx, id, kbIDs)
}

// answerMarker is an Image marker as a model may write it, alt text and all; group 1 is the id.
var answerMarker = regexp.MustCompile(`!\[[^\]\n]*\]\(image:([^)\s]*)\)`)

// markerFilter sits between the chat Model's stream and the client. Markers of allowed Images
// pass in their canonical form (extract.MarkerOf); any other marker, one the model made up, is
// dropped. Text that may be the start of a marker is held back until it is complete, so the
// client never sees a marker the final answer does not have.
type markerFilter struct {
	allowed map[uuid.UUID]bool
	held    string
}

// push takes the next piece of the stream and returns what can be sent now.
func (f *markerFilter) push(d string) string {
	s := f.held + d
	var out strings.Builder
	last := 0
	for _, m := range answerMarker.FindAllStringSubmatchIndex(s, -1) {
		out.WriteString(s[last:m[0]])
		if id, err := uuid.Parse(s[m[2]:m[3]]); err == nil && f.allowed[id] {
			out.WriteString(extract.MarkerOf(id))
		}
		last = m[1]
	}
	tail, cut := s[last:], len(s)-last
	for i := range len(tail) {
		if tail[i] == '!' && partialMarker(tail[i:]) {
			cut = i
			break
		}
	}
	out.WriteString(tail[:cut])
	f.held = tail[cut:]
	return out.String()
}

// flush returns the text still held back once the stream has ended: it never became a marker.
func (f *markerFilter) flush() string {
	h := f.held
	f.held = ""
	return h
}

// partialMarker reports whether s, which starts with "!" and holds no whole marker, may still
// grow into one. Past 200 bytes it is just text with a "![" in it, and is let go.
func partialMarker(s string) bool {
	const open = "(image:"
	switch {
	case len(s) > 200:
		return false
	case s == "!":
		return true
	case s[1] != '[':
		return false
	}
	alt, rest, closed := strings.Cut(s[2:], "]")
	if !closed {
		return !strings.Contains(alt, "\n")
	}
	if len(rest) <= len(open) {
		return strings.HasPrefix(open, rest)
	}
	return strings.HasPrefix(rest, open) && !strings.ContainsAny(rest[len(open):], ") \n\t")
}
