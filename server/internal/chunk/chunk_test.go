package chunk_test

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"rag-assistant/server/internal/chunk"
)

func texts(cs []chunk.Chunk) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Text
	}
	return out
}

func TestSplit_PrefersTheSeparatorAndKeepsEveryChunkWithinSize(t *testing.T) {
	paras := "Знак 1.1 Железнодорожный переезд со шлагбаумом.\n\nЗнак 1.2 Железнодорожный переезд без шлагбаума.\n\nЗнак 1.3 Однопутная железная дорога."
	got := texts(chunk.Split(paras, 40, 0, "paragraph"))
	want := strings.Split(paras, "\n\n")
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("one paragraph per Chunk:\nwant %q\ngot  %q", want, got)
	}

	long := strings.Repeat("слово ", 200) + strings.Repeat("я", 300) // no separator in the tail
	for _, sep := range chunk.Separators {
		for _, c := range chunk.Split(long, 20, 5, sep) {
			if c.Tokens > 20 || !utf8.ValidString(c.Text) {
				t.Fatalf("%s: Chunk over 20 tokens or cut inside a letter: %d %q", sep, c.Tokens, c.Text)
			}
		}
	}
}

func TestSplit_NeighboursShareTheOverlap(t *testing.T) {
	text := "one. two. three. four. five. six. seven. eight."
	cs := texts(chunk.Split(text, 4, 2, "sentence")) // 16 bytes a Chunk, 8 shared
	if len(cs) < 2 {
		t.Fatalf("want several Chunks, got %q", cs)
	}
	for i := 1; i < len(cs); i++ {
		prevLast := cs[i-1][strings.LastIndex(strings.TrimSuffix(cs[i-1], "."), ". ")+2:]
		if !strings.HasPrefix(cs[i], prevLast) {
			t.Errorf("Chunk %d %q should start with the end of the previous one %q", i, cs[i], prevLast)
		}
	}
}

func TestTokens_ErrHighForEveryScript(t *testing.T) {
	for _, tc := range []struct {
		text    string
		atLeast int // what cl100k-style tokenizers give, roughly
	}{
		{"the quick brown fox", 4},
		{"Железнодорожный переезд", 8},
		{"鉄道踏切の標識", 7},
	} {
		if got := chunk.Tokens(tc.text); got < tc.atLeast {
			t.Errorf("Tokens(%q) = %d, want at least %d", tc.text, got, tc.atLeast)
		}
	}
}

func TestSplit_OverlapCrossesWhereALongParagraphWasCutFiner(t *testing.T) {
	text := "intro.\n\nalpha beta gamma delta epsilon zeta eta theta iota kappa"
	cs := texts(chunk.Split(text, 6, 3, "paragraph")) // 24 ASCII characters a Chunk, 12 shared
	for i := 1; i < len(cs); i++ {
		last := cs[i-1][strings.LastIndex(cs[i-1], " ")+1:]
		if !strings.Contains(cs[i], last) {
			t.Errorf("Chunk %d %q should repeat the end %q of the previous one", i, cs[i], last)
		}
	}
}

func TestHash_IgnoresCaseWhitespaceAndCompatibilityForms(t *testing.T) {
	if !bytes.Equal(chunk.Hash("Срок  оплаты\n30 ДНЕЙ"), chunk.Hash("срок оплаты 30 дней")) {
		t.Error("case and whitespace must not change the hash")
	}
	if !bytes.Equal(chunk.Hash("ﬁle №１"), chunk.Hash("file No1")) {
		t.Error("NFKC forms must hash alike")
	}
	if bytes.Equal(chunk.Hash("a"), chunk.Hash("b")) {
		t.Error("different texts must hash apart")
	}
}
