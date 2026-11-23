package chunk_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"rag-assistant/server/internal/chunk"
	"rag-assistant/server/internal/extract"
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

func TestSplit_NeverCutsAnImageMarkerAndDoesNotCountItAgainstTheSize(t *testing.T) {
	m := func(i int) string { return fmt.Sprintf("![](image:00000000-0000-5000-8000-%012d)", i) }
	// A caption and its image fit one Chunk: markers cost nothing, only the text is embedded.
	caption := "Знак 1.13 Крутой спуск"
	paras := caption + "\n" + m(1) + " " + m(2) + "\n\nЗнак 1.14 Крутой подъём\n" + m(3)
	got := texts(chunk.Split(paras, chunk.Tokens(caption)+1, 0, "paragraph"))
	if len(got) != 2 || got[0] != caption+"\n"+m(1)+" "+m(2) || got[1] != "Знак 1.14 Крутой подъём\n"+m(3) {
		t.Errorf("want each sign with its images, got %q", got)
	}

	// Markers glued to each other and to words, with no separator to cut at, stay whole.
	glued := strings.Repeat("я", 30) + m(4) + m(5) + "слово" + m(6) + strings.Repeat("ж", 30)
	for _, sep := range chunk.Separators {
		cs := chunk.Split(glued, 3, 1, sep)
		var seen []string
		for _, c := range cs {
			if c.Tokens > 3 || strings.Count(c.Text, "![](") != len(extract.Marker.FindAllString(c.Text, -1)) {
				t.Fatalf("%s: a Chunk over size or with a cut marker: %d %q", sep, c.Tokens, c.Text)
			}
			seen = append(seen, extract.Marker.FindAllString(c.Text, -1)...)
		}
		for i := 4; i <= 6; i++ {
			if !slices.Contains(seen, m(i)) {
				t.Errorf("%s: marker %d is lost: %q", sep, i, texts(cs))
			}
		}
	}

	// A Chunk with nothing but images has nothing to embed, so there is none.
	if cs := chunk.Split(m(7)+"\n\n"+m(8), 10, 0, "paragraph"); len(cs) != 0 {
		t.Errorf("want no Chunk of images alone, got %q", texts(cs))
	}
}

func TestEmbedText_LeavesTheMarkersOut(t *testing.T) {
	m := "![](image:00000000-0000-5000-8000-000000000001)"
	if got := chunk.EmbedText("Знак 1.13 " + m + " Крутой спуск\n" + m); got != "Знак 1.13 Крутой спуск" {
		t.Errorf("got %q", got)
	}
	if got := chunk.EmbedText("Без картинок\nвторая строка"); got != "Без картинок\nвторая строка" {
		t.Errorf("text without markers is embedded as it is, got %q", got)
	}
}

func TestSplit_WithoutOverlapEveryMarkerLandsInExactlyOneChunk(t *testing.T) {
	m := func(i int) string { return fmt.Sprintf("![](image:00000000-0000-5000-8000-%012d)", i) }
	full := "Знак 1.13 Крутой спуск"
	cases := map[string]string{
		"text fills the chunk, then one image":       full + "\n\n" + m(1),
		"text fills the chunk, an image, then text":  full + "\n\n" + m(1) + "\n\nЗнак 1.14 Крутой подъём",
		"an image first, then text that fills it":    m(1) + "\n\n" + full + "\n\n" + full,
		"images between full paragraphs":             full + "\n\n" + m(1) + " " + m(2) + "\n\n" + full + "\n\n" + m(3),
		"an image glued to the end of a long phrase": full + " " + full + m(1),
		"an image glued inside a word cut by letter": strings.Repeat("я", 40) + m(1) + m(2) + strings.Repeat("ж", 40),
	}
	for name, text := range cases {
		want := extract.Marker.FindAllString(text, -1)
		for size := chunk.Tokens(full) - 2; size <= chunk.Tokens(full)+4; size++ {
			for _, sep := range chunk.Separators {
				var got []string
				for _, c := range chunk.Split(text, size, 0, sep) {
					got = append(got, extract.Marker.FindAllString(c.Text, -1)...)
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s, size %d, %s: want each marker once, in order, got %q", name, size, sep, got)
				}
			}
		}
	}
}
