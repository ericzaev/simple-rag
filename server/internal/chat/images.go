package chat

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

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

// imageLinkTTL is how long a signed Image URL works (ADR 0007).
const imageLinkTTL = time.Hour

// ErrBadImageLink means a signed Image URL has expired, or its signature is not ours for that
// Image and expiry.
var ErrBadImageLink = errors.New("the image link has expired or its signature does not match")

// SignImage returns a signature that lets whoever holds it open the Image until exp (Unix
// seconds), an hour from now, without any other credential.
func (s *Service) SignImage(id uuid.UUID) (exp int64, sig string) {
	exp = time.Now().Add(imageLinkTTL).Unix()
	return exp, s.imageSig(id, exp)
}

// SignedImage opens the Image a SignImage signature grants until it expires, else ErrBadImageLink.
// Like any Image, only one of an indexed Document is served (knowledge.ErrNotFound otherwise).
func (s *Service) SignedImage(ctx context.Context, id uuid.UUID, exp int64, sig string) (knowledge.ImageFile, error) {
	if time.Now().Unix() > exp || subtle.ConstantTimeCompare([]byte(sig), []byte(s.imageSig(id, exp))) != 1 {
		return knowledge.ImageFile{}, ErrBadImageLink
	}
	return s.knowledge.Image(ctx, id, nil)
}

func (s *Service) imageSig(id uuid.UUID, exp int64) string {
	m := hmac.New(sha256.New, s.imageKey)
	fmt.Fprintf(m, "%s.%d", id, exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// ImageLink is an Image with a URL that serves it without any other credential until it expires.
type ImageLink struct {
	ID  uuid.UUID
	URL string // /v1/images/<id>?exp=<unix>&sig=<signature> (ADR 0007)
}

// imageIDs are the Images of the Chunks: the only ones an answer from them may show.
func imageIDs(chunks []Chunk) map[uuid.UUID]bool {
	ids := map[uuid.UUID]bool{}
	for _, c := range chunks {
		for _, id := range c.ImageIDs {
			ids[id] = true
		}
	}
	return ids
}

// links rewrites Image markers into signed URLs for an App's API Key (ADR 0007): those of allowed
// Images, each signed once so the pieces of a stream add up to its answer; any other marker is
// removed, since the URL is the credential. signed lists them in order. A nil *links keeps markers.
type links struct {
	s       *Service
	allowed map[uuid.UUID]bool
	urls    map[uuid.UUID]string
	signed  []ImageLink
}

func (s *Service) links(allowed map[uuid.UUID]bool) *links {
	return &links{s: s, allowed: allowed, urls: map[uuid.UUID]string{}, signed: []ImageLink{}}
}

func (l *links) url(id uuid.UUID) string {
	if u, ok := l.urls[id]; ok {
		return u
	}
	exp, sig := l.s.SignImage(id)
	u := fmt.Sprintf("/v1/images/%s?exp=%d&sig=%s", id, exp, sig)
	l.urls[id] = u
	l.signed = append(l.signed, ImageLink{id, u})
	return u
}

func (l *links) text(s string) string {
	if l == nil {
		return s
	}
	return extract.Marker.ReplaceAllStringFunc(s, func(m string) string {
		id := uuid.MustParse(extract.Marker.FindStringSubmatch(m)[1])
		if !l.allowed[id] {
			return ""
		}
		return "![](" + l.url(id) + ")"
	})
}

// chunks returns copies of cs with their text's markers signed, and signs their Images too.
func (l *links) chunks(cs []Chunk) []Chunk {
	out := slices.Clone(cs)
	for i := range out {
		out[i].Text = l.text(out[i].Text)
		for _, id := range out[i].ImageIDs {
			if l.allowed[id] {
				l.url(id)
			}
		}
	}
	return out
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
