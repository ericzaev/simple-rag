// Package extract turns an uploaded file's bytes into normalized text. It is a pure seam:
// no database, no files volume, no network.
package extract

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/charmap"
	unicode16 "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/unicode/norm"
)

// Result is what a file yields.
type Result struct {
	Text string
}

// Supported reports whether files named like name can be extracted, by extension.
func Supported(name string) bool {
	switch ext(name) {
	case ".txt", ".md", ".html", ".htm", ".csv", ".docx":
		return true
	}
	return false
}

// Extract returns the normalized text of the file name holding data. maxUnzipped caps
// what a zip-based format may unpack to, so a zip bomb fails instead of eating memory.
// The error says, in words an Admin can act on, why a file could not be extracted.
func Extract(name string, data []byte, maxUnzipped int64) (Result, error) {
	var text string
	var err error
	switch ext(name) {
	case ".txt", ".md":
		text = decode(data)
	case ".html", ".htm":
		text, err = htmlText(decode(data))
	case ".csv":
		text, err = csvText(decode(data))
	case ".docx":
		text, err = docxText(data, maxUnzipped)
	default:
		return Result{}, fmt.Errorf("%q files cannot be extracted", ext(name))
	}
	if err != nil {
		return Result{}, err
	}
	if strings.ContainsRune(text, 0) {
		return Result{}, errors.New("the file holds NUL characters, so it is binary or UTF-16 without a byte-order mark; save it as UTF-8 text")
	}
	return Result{Text: normalize(text)}, nil
}

func ext(name string) string { return strings.ToLower(filepath.Ext(name)) }

// decode reads text as UTF-16 when it starts with a UTF-16 byte-order mark, as UTF-8
// without a BOM, or else as Windows-1251.
// ponytail: guesses Windows-1251 for any non-UTF-8 text (the usual legacy encoding of
// Russian files); detect the charset if other legacy encodings show up.
func decode(data []byte) string {
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		// The BOM picks the byte order and is dropped; invalid pairs become U+FFFD.
		out, _ := unicode16.UTF16(unicode16.BigEndian, unicode16.ExpectBOM).NewDecoder().Bytes(data)
		return string(out)
	}
	data = bytes.TrimPrefix(data, []byte("\uFEFF"))
	if utf8.Valid(data) {
		return string(data)
	}
	out, _ := charmap.Windows1251.NewDecoder().Bytes(data) // every byte maps, so it cannot fail
	return string(out)
}

const (
	wordNS = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	mcNS   = "http://schemas.openxmlformats.org/markup-compatibility/2006"
)

// docxText reads the body text of word/document.xml. Headers, footers, footnotes and
// comments live in other parts and are left out, as are deleted text and field codes.
func docxText(data []byte, maxUnzipped int64) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("the file is not a valid docx: %v", err)
	}
	var doc *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			doc = f
		}
	}
	if doc == nil {
		return "", errors.New("the file is not a valid docx: it has no word/document.xml")
	}
	tooBig := fmt.Errorf("the docx unpacks to more than %d bytes, the limit (MAX_UNZIPPED_BYTES); it may be a zip bomb", maxUnzipped)
	if doc.UncompressedSize64 > uint64(maxUnzipped) {
		return "", tooBig
	}
	rc, err := doc.Open()
	if err != nil {
		return "", fmt.Errorf("the file is not a valid docx: %v", err)
	}
	defer rc.Close()
	lr := &io.LimitedReader{R: rc, N: maxUnzipped + 1} // the size in the header may lie

	var b strings.Builder
	d := xml.NewDecoder(lr)
	inText, skip, tables := false, 0, 0
	for {
		tok, err := d.Token()
		if lr.N <= 0 {
			return "", tooBig
		}
		if err == io.EOF {
			return b.String(), nil
		}
		if err != nil {
			return "", fmt.Errorf("the docx is damaged: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skip > 0 || t.Name.Space == mcNS && t.Name.Local == "Fallback" {
				skip++ // a Fallback repeats its Choice in older markup
				continue
			}
			if t.Name.Space != wordNS {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				b.WriteByte('\t')
			case "br", "cr":
				b.WriteByte('\n')
			case "noBreakHyphen":
				b.WriteByte('-')
			case "tbl":
				tables++
			case "tc":
				if s := b.String(); s != "" && s[len(s)-1] != '\n' {
					b.WriteString(" | ")
				}
			}
		case xml.EndElement:
			if skip > 0 {
				skip--
				continue
			}
			if t.Name.Space != wordNS {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if tables > 0 {
					b.WriteByte(' ') // paragraphs in a cell stay on the row's line
				} else {
					b.WriteByte('\n')
				}
			case "tr":
				b.WriteByte('\n')
			case "tbl":
				tables--
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText && skip == 0 {
				b.Write(t)
			}
		}
	}
}

// htmlText keeps the text of the body: block elements become line breaks (paragraph-like
// ones blank lines), and non-content elements are dropped.
func htmlText(s string) (string, error) {
	root, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return "", fmt.Errorf("the html cannot be parsed: %v", err)
	}
	var b strings.Builder
	breakLines := func(n int) {
		out := b.String()
		if out == "" {
			return
		}
		for have := len(out) - len(strings.TrimRight(out, "\n")); have < n; have++ {
			b.WriteByte('\n')
		}
	}
	var walk func(n *html.Node, pre bool)
	walk = func(n *html.Node, pre bool) {
		switch n.Type {
		case html.TextNode:
			if pre {
				b.WriteString(n.Data)
				return
			}
			// Source line breaks inside a paragraph are just spaces.
			if f := strings.Join(strings.Fields(n.Data), " "); f != "" {
				if r, _ := utf8.DecodeRuneInString(n.Data); unicode.IsSpace(r) {
					b.WriteByte(' ')
				}
				b.WriteString(f)
				if r, _ := utf8.DecodeLastRuneInString(n.Data); unicode.IsSpace(r) {
					b.WriteByte(' ')
				}
			}
			return
		case html.ElementNode:
			switch n.Data {
			case "head", "script", "style", "noscript", "template", "svg":
				return
			case "br":
				b.WriteByte('\n')
				return
			case "td", "th":
				b.WriteByte(' ')
			}
		}
		lines := blockLines[n.Data]
		if n.Type == html.ElementNode && lines > 0 {
			breakLines(lines)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, pre || n.Data == "pre")
		}
		if n.Type == html.ElementNode && lines > 0 {
			breakLines(lines)
		}
	}
	walk(root, false)
	return b.String(), nil
}

// blockLines is how many line breaks surround each block element: 2 (a blank line) for
// paragraph-like ones, 1 for line-like ones.
var blockLines = map[string]int{
	"p": 2, "h1": 2, "h2": 2, "h3": 2, "h4": 2, "h5": 2, "h6": 2, "ul": 2, "ol": 2, "dl": 2, "table": 2,
	"pre": 2, "blockquote": 2, "section": 2, "article": 2, "header": 2, "footer": 2, "main": 2,
	"aside": 2, "nav": 2, "figure": 2, "form": 2, "hr": 2,
	"div": 1, "li": 1, "tr": 1, "dt": 1, "dd": 1, "caption": 1, "figcaption": 1, "address": 1,
}

// csvText writes each row as "header: value" pairs on one line, so a Chunk keeps a row's
// meaning. The delimiter is whichever of , ; and tab the first line uses most.
func csvText(s string) (string, error) {
	first, _, _ := strings.Cut(s, "\n")
	r := csv.NewReader(strings.NewReader(s))
	r.Comma = ','
	for _, c := range []rune{';', '\t'} {
		if strings.Count(first, string(c)) > strings.Count(first, string(r.Comma)) {
			r.Comma = c
		}
	}
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	rows, err := r.ReadAll()
	if err != nil {
		return "", fmt.Errorf("the csv cannot be parsed: %v", err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	header := rows[0]
	if len(rows) == 1 {
		return strings.Join(header, "; "), nil
	}
	var b strings.Builder
	for _, row := range rows[1:] {
		var pairs []string
		for i, v := range row {
			if v = strings.TrimSpace(v); v == "" {
				continue
			}
			if i < len(header) && strings.TrimSpace(header[i]) != "" {
				v = strings.TrimSpace(header[i]) + ": " + v
			}
			pairs = append(pairs, v)
		}
		b.WriteString(strings.Join(pairs, "; "))
		b.WriteByte('\n')
	}
	return b.String(), nil
}

var (
	invisible   = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u00AD", "", "\u200B", "", "\uFEFF", "")
	spaceRun    = regexp.MustCompile(`[^\S\n\f]+`)
	blankLines  = regexp.MustCompile(`\n{3,}`)
	digitRun    = regexp.MustCompile(`\d+`)
	headerLines = 2 // lines at the top and at the bottom of a page that may be a header or footer
)

// normalize applies NFKC, fixes Latin look-alikes in Cyrillic words, collapses spaces,
// drops repeated page headers and footers (pages are split by form feeds), and leaves at
// most one blank line in a row.
func normalize(s string) string {
	s = invisible.Replace(norm.NFKC.String(s))
	s = fixHomoglyphs(s)
	lines := strings.Split(spaceRun.ReplaceAllString(s, " "), "\n")
	for i, l := range lines {
		lines[i] = strings.Trim(l, " ") // not \f, which splits pages
	}
	s = dropHeadersFooters(strings.Join(lines, "\n"))
	return strings.TrimSpace(blankLines.ReplaceAllString(s, "\n\n"))
}

// dropHeadersFooters removes lines that sit within the top or bottom headerLines non-blank
// lines of at least half the pages (and of 3 or more). Digits are ignored when comparing,
// so "Page 3 of 10" matches on every page.
// ponytail: exact-line heuristic; fuzzy matching if real headers vary more than their digits.
func dropHeadersFooters(s string) string {
	pages := strings.Split(s, "\f")
	if len(pages) < 3 {
		return strings.Join(pages, "\n")
	}
	key := func(l string) string { return digitRun.ReplaceAllString(l, "#") }
	edges := make([]map[int]bool, len(pages)) // per page: indexes of its edge lines
	seen := map[string]int{}
	for p, page := range pages {
		lines := strings.Split(page, "\n")
		var nonBlank []int
		for i, l := range lines {
			if l != "" {
				nonBlank = append(nonBlank, i)
			}
		}
		edges[p] = map[int]bool{}
		for j, i := range nonBlank {
			if j < headerLines || j >= len(nonBlank)-headerLines {
				edges[p][i] = true
			}
		}
		keys := map[string]bool{}
		for i := range edges[p] {
			keys[key(lines[i])] = true
		}
		for k := range keys {
			seen[k]++
		}
	}
	out := make([]string, len(pages))
	for p, page := range pages {
		var kept []string
		for i, l := range strings.Split(page, "\n") {
			if n := seen[key(l)]; edges[p][i] && n >= 3 && 2*n >= len(pages) {
				continue
			}
			kept = append(kept, l)
		}
		out[p] = strings.Join(kept, "\n")
	}
	return strings.Join(out, "\n")
}

// cyrillicTwin maps Latin letters to the Cyrillic letters they look like.
var cyrillicTwin = map[rune]rune{
	'a': 'а', 'A': 'А', 'B': 'В', 'c': 'с', 'C': 'С', 'e': 'е', 'E': 'Е', 'ë': 'ё', 'Ë': 'Ё',
	'H': 'Н', 'k': 'к', 'K': 'К', 'ĸ': 'к', 'M': 'М', 'o': 'о', 'O': 'О', 'p': 'р', 'P': 'Р',
	'T': 'Т', 'x': 'х', 'X': 'Х', 'y': 'у', 'Y': 'У',
}

// oneLetterWords are the lowercase Latin look-alikes of Russian one-letter words.
var oneLetterWords = map[rune]bool{'a': true, 'o': true, 'c': true, 'y': true, 'k': true, 'ĸ': true}

// fixHomoglyphs makes a word Cyrillic when its Latin letters all have Cyrillic twins and
// it holds a Cyrillic letter too, or it is a lone lowercase look-alike of a Russian one-letter
// word (а, о, с, у, к) next to a Cyrillic word. A word with any other Latin letter ("SMSка")
// and a lone capital ("категории B", "витамин C") are left alone.
func fixHomoglyphs(s string) string {
	rs := []rune(s)
	type word struct {
		start, end         int
		cyrillic, twinOnly bool // twinOnly: has Latin letters, all of them with twins
	}
	var words []word
	for i := 0; i < len(rs); {
		if !unicode.IsLetter(rs[i]) {
			i++
			continue
		}
		w := word{start: i, twinOnly: true}
		latin := false
		for ; i < len(rs) && unicode.IsLetter(rs[i]); i++ {
			switch _, twin := cyrillicTwin[rs[i]]; {
			case unicode.Is(unicode.Cyrillic, rs[i]):
				w.cyrillic = true
			case twin:
				latin = true
			case unicode.Is(unicode.Latin, rs[i]):
				latin, w.twinOnly = true, false
			}
		}
		w.end, w.twinOnly = i, w.twinOnly && latin
		words = append(words, w)
	}
	for k, w := range words {
		if !w.twinOnly {
			continue
		}
		nextToCyrillic := k > 0 && words[k-1].cyrillic || k+1 < len(words) && words[k+1].cyrillic
		if !w.cyrillic && !(w.end-w.start == 1 && oneLetterWords[rs[w.start]] && nextToCyrillic) {
			continue
		}
		for i := w.start; i < w.end; i++ {
			if c, ok := cyrillicTwin[rs[i]]; ok {
				rs[i] = c
			}
		}
	}
	return string(rs)
}
