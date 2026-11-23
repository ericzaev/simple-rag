// Package chunk splits a Document's text into Chunks with a recursive splitter driven by
// the Knowledge Base's chunk size, overlap and separator.
package chunk

import (
	"crypto/sha256"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Separators are the values a Knowledge Base's separator setting takes.
var Separators = []string{"paragraph", "line", "sentence"}

// Cut levels from coarse to fine. A piece still too long after one level is cut at the
// next; past the last level it is cut between characters.
var (
	sentenceEnds = []string{". ", "! ", "? ", "… ", ".\n", "!\n", "?\n"}
	levels       = map[string][][]string{
		"paragraph": {{"\n\n"}, {"\n"}, sentenceEnds, {" "}},
		"line":      {{"\n"}, sentenceEnds, {" "}},
		"sentence":  {append([]string{"\n"}, sentenceEnds...), {" "}},
	}
)

type Chunk struct {
	Text   string
	Tokens int
	Hash   []byte // sha256 of the normalized text
}

// Tokens estimates the token count offline, per character: an ASCII character is ¼ of a
// token (English averages about 4 characters a token), a 2-byte one such as Cyrillic is ¾
// (3× English, the top of what cl100k-style tokenizers give Russian), and a 3- or 4-byte
// one such as CJK is 1½. Real tokenizers rarely count higher, so a Chunk stays within a
// Model's limit.
// ponytail: per-script estimate, embed a real BPE (tiktoken-go cl100k) if exact counts ever matter.
func Tokens(s string) int { return (quarters(s) + 3) / 4 }

// quarters is the estimate in quarter tokens. It adds up exactly over concatenation,
// which lets the splitter budget pieces by summing.
func quarters(s string) int {
	n := 0
	for _, r := range s {
		switch l := utf8.RuneLen(r); {
		case l == 1:
			n++
		case l == 2:
			n += 3
		default: // 3 or 4 bytes, and invalid bytes
			n += 6
		}
	}
	return n
}

// Split cuts text into Chunks of at most size tokens, neighbours sharing up to overlap
// tokens, preferring the cuts of separator. Blank Chunks are dropped.
func Split(text string, size, overlap int, separator string) []Chunk {
	var out []Chunk
	for _, t := range merge(atoms(text, levels[separator], size*4), size*4, overlap*4) {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, Chunk{Text: t, Tokens: Tokens(t), Hash: Hash(t)})
		}
	}
	return out
}

// Hash is the sha256 of the text after NFKC, lower-casing and collapsing whitespace, so
// Chunks that differ only in those ways hash the same.
func Hash(text string) []byte {
	h := sha256.Sum256([]byte(strings.Join(strings.Fields(strings.ToLower(norm.NFKC.String(text))), " ")))
	return h[:]
}

// atoms cuts text into pieces of at most max quarter tokens, cutting each piece only as
// finely as it needs. Merging them all in one pass keeps the overlap across the places
// where a long piece was cut finer.
func atoms(text string, lvls [][]string, max int) []string {
	if quarters(text) <= max {
		return []string{text}
	}
	if len(lvls) == 0 {
		return runes(text) // a single character over max (size 1 and CJK) becomes a Chunk alone
	}
	var out []string
	for _, p := range cutAfter(text, lvls[0]) {
		out = append(out, atoms(p, lvls[1:], max)...)
	}
	return out
}

// merge packs consecutive pieces into windows of at most max quarter tokens; each new
// window starts with the previous one's trailing pieces, up to overlap.
func merge(pieces []string, max, overlap int) []string {
	var out, win []string
	n := 0
	for _, p := range pieces {
		q := quarters(p)
		if n+q > max && len(win) > 0 {
			out = append(out, strings.Join(win, ""))
			for len(win) > 0 && (n > overlap || n+q > max) {
				n -= quarters(win[0])
				win = win[1:]
			}
		}
		win = append(win, p)
		n += q
	}
	if len(win) > 0 {
		out = append(out, strings.Join(win, ""))
	}
	return out
}

// cutAfter splits text after every occurrence of any of seps, keeping the separators.
func cutAfter(text string, seps []string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		for _, sep := range seps {
			if strings.HasPrefix(text[i:], sep) {
				i += len(sep) - 1
				out = append(out, text[start:i+1])
				start = i + 1
				break
			}
		}
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

func runes(text string) []string {
	out := make([]string, 0, utf8.RuneCountInString(text))
	for i := 0; i < len(text); {
		_, n := utf8.DecodeRuneInString(text[i:])
		out = append(out, text[i:i+n])
		i += n
	}
	return out
}
