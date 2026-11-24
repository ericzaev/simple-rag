// Package extract turns an uploaded file's bytes into normalized text. It is a pure seam:
// no database, no files volume, no network. PDFs go through poppler's pdftotext (ADR 0006).
package extract

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/charmap"
	unicode16 "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/unicode/norm"
)

// Result is what a file yields: the text, with a marker (MarkerOf) where each Image was,
// and those Images, each once, in order of first marker.
type Result struct {
	Text   string
	Images []Image
	// ImagesDropped counts a PDF's Images left out, each once: past MaxPDFImages or
	// MaxPDFImageBytes, or past what pdfimages may write.
	ImagesDropped int
	// ImagesErr says why a PDF's image extraction stopped short, its text being kept: with no
	// Images when it failed, with those before it when pdfimages wrote too much; nil when it
	// ran through.
	ImagesErr error
}

// Limits bound what extracting one file may cost.
type Limits struct {
	MaxUnzipped      int64         // what a docx may unpack to
	MaxText          int64         // the most text one file may yield
	PDFTimeout       time.Duration // how long pdftotext and then pdfimages may run on one PDF, together
	PDFMemory        int64         // the address space pdftotext and pdfimages may use, in bytes (enforced on Linux)
	MaxPDFImages     int           // the most Images one PDF may yield
	MaxPDFImageBytes int64         // the most image bytes one PDF may yield
}

// Supported reports whether files named like name can be extracted, by extension.
func Supported(name string) bool {
	switch ext(name) {
	case ".txt", ".md", ".html", ".htm", ".csv", ".docx", ".pdf":
		return true
	}
	return false
}

// Extract returns the normalized text of the file name holding data, within limits, so a
// zip bomb or a hostile PDF fails instead of eating memory or time. The error says, in words
// an Admin can act on, why a file could not be extracted; when ctx ends first, it wraps
// ctx's error instead.
func Extract(ctx context.Context, name string, data []byte, limits Limits) (Result, error) {
	var text string
	var err error
	im := &images{}
	pdfDeadline := time.Now().Add(limits.PDFTimeout) // one for a PDF's text and then its images
	switch ext(name) {
	case ".txt":
		text = decode(data)
	case ".md":
		text = mdText(decode(data), im)
	case ".html", ".htm":
		text, err = htmlText(decode(data), im)
	case ".csv":
		text, err = csvText(decode(data))
	case ".docx":
		text, err = docxText(data, limits.MaxUnzipped, im)
	case ".pdf":
		text, err = pdfText(ctx, pdfDeadline, data, limits)
	default:
		return Result{}, fmt.Errorf("%q files cannot be extracted", ext(name))
	}
	if err == nil {
		text, err = clean(text, limits.MaxText)
	}
	if err != nil {
		return Result{}, err
	}
	var res Result
	if ext(name) == ".pdf" {
		// Checked before the Images are added: page-sized ones are skipped anyway, and a scan
		// is not a Document made of pictures.
		if strings.TrimSpace(text) == "" {
			return Result{}, errors.New("the PDF has no text layer (it is probably a scan); OCR is not supported")
		}
		withImages, dropped, why := pdfImages(ctx, pdfDeadline, data, text, limits, im)
		if ctx.Err() != nil {
			return Result{}, fmt.Errorf("extracting the PDF's images: %w", ctx.Err())
		}
		if withImages != "" {
			text = withImages
		}
		res.ImagesDropped, res.ImagesErr = dropped, why
	}
	// After NFKC, which can turn full-width look-alikes into a marker.
	res.Text = disarm(normalize(text), im.seen)
	res.Images = im.referenced(res.Text)
	return res, nil
}

// NormalizeText normalizes text that came from no file, raw text or a Transcript, as Extract
// normalizes a file's text, within maxText bytes. Marker-shaped text in it is disarmed.
func NormalizeText(text string, maxText int64) (string, error) {
	text, err := clean(text, maxText)
	if err != nil {
		return "", err
	}
	return disarm(normalize(text), nil), nil
}

// clean caps text at maxText bytes, refuses NUL, and applies NFKC and drops invisible characters.
func clean(text string, maxText int64) (string, error) {
	if int64(len(text)) > maxText {
		return "", errTooMuchText(maxText)
	}
	if strings.ContainsRune(text, 0) {
		return "", errors.New("the text holds NUL characters, so it is binary or UTF-16 without a byte-order mark; save it as UTF-8 text")
	}
	return invisible.Replace(norm.NFKC.String(text)), nil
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
	wordNS    = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	mcNS      = "http://schemas.openxmlformats.org/markup-compatibility/2006"
	drawingNS = "http://schemas.openxmlformats.org/drawingml/2006/main"
	vmlNS     = "urn:schemas-microsoft-com:vml"
	relNS     = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
)

// docxText reads the body text of word/document.xml. Headers, footers, footnotes and
// comments live in other parts and are left out, as are deleted text and field codes.
// Images, DrawingML (a:blip) and legacy VML (v:imagedata) alike, become markers.
// Everything unpacked, images included, counts against maxUnzipped.
func docxText(data []byte, maxUnzipped int64, im *images) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("the file is not a valid docx: %v", err)
	}
	parts := map[string]*zip.File{}
	for _, f := range zr.File {
		parts[f.Name] = f
	}
	doc := parts["word/document.xml"]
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

	// readPart unpacks another part within what is left of the budget; nil when it is missing.
	readPart := func(name string) ([]byte, error) {
		f := parts[name]
		if f == nil {
			return nil, nil
		}
		r, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("the docx is damaged: %v", err)
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, lr.N))
		if lr.N -= int64(len(b)); lr.N <= 0 {
			return nil, tooBig
		}
		if err != nil {
			return nil, fmt.Errorf("the docx is damaged: %v", err)
		}
		return b, nil
	}
	rels, err := readPart("word/_rels/document.xml.rels")
	if err != nil {
		return "", err
	}
	targets := relTargets(rels)
	markers := map[string]string{} // by part name: an image used twice is read once
	imageRef := func(t xml.StartElement) (string, error) {
		var rel xml.Name
		switch {
		case t.Name.Space == drawingNS && t.Name.Local == "blip":
			rel = xml.Name{Space: relNS, Local: "embed"} // r:link, a linked file, is not followed
		case t.Name.Space == vmlNS && t.Name.Local == "imagedata":
			rel = xml.Name{Space: relNS, Local: "id"}
		default:
			return "", nil
		}
		for _, a := range t.Attr {
			part, ok := targets[a.Value]
			if a.Name != rel || !ok {
				continue
			}
			if m, ok := markers[part]; ok {
				return m, nil
			}
			data, err := readPart(part)
			if err != nil {
				return "", err
			}
			markers[part] = im.add(data)
			return markers[part], nil
		}
		return "", nil
	}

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
				skip++ // a Fallback repeats its Choice in older markup (VML for a DrawingML group)
				continue
			}
			if t.Name.Space == wordNS && (t.Name.Local == "del" || t.Name.Local == "moveFrom") {
				skip++ // a tracked deletion, or where moved content was: not in the document
				continue
			}
			m, err := imageRef(t)
			if err != nil {
				return "", err
			}
			b.WriteString(m)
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

// pdfText runs pdftotext on data fed through stdin. It is killed at deadline (limits.PDFTimeout
// from the start) or when ctx ends, or once it writes more than limits.MaxText bytes; on Linux
// it also runs under an address-space limit of limits.PDFMemory. Pages come back separated by
// form feeds, which normalize uses to drop repeated headers and footers.
func pdfText(ctx context.Context, deadline time.Time, data []byte, limits Limits) (string, error) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", errors.New("PDF text cannot be extracted: pdftotext (poppler-utils) is not installed on the server")
	}
	tctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	out := &cappedBuffer{max: limits.MaxText, full: cancel}
	err = poppler(tctx, bin, limits.PDFMemory, 0, bytes.NewReader(data), out, "-q", "-enc", "UTF-8", "-", "-")
	if err == nil {
		return out.buf.String(), nil
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("extracting the PDF: %w", ctx.Err())
	case out.over:
		return "", errTooMuchText(limits.MaxText)
	case tctx.Err() != nil:
		return "", fmt.Errorf("pdftotext did not finish within %v (PDFTOTEXT_TIMEOUT); the PDF may be malformed", limits.PDFTimeout)
	case !errors.As(err, &exit):
		return "", fmt.Errorf("pdftotext failed: %w", err)
	case exit.ExitCode() == 1:
		return "", errors.New("the file is not a valid PDF, or it is damaged or password-protected")
	case exit.ExitCode() == 3:
		return "", errors.New("the PDF does not permit copying its text")
	case exit.ExitCode() == 125 && runtime.GOOS == "linux":
		return "", fmt.Errorf("pdftotext cannot be given its memory limit of %d bytes (PDFTOTEXT_MAX_MEMORY_BYTES): it is above the server's hard limit", limits.PDFMemory)
	case exit.ExitCode() == -1: // a signal; ours are handled above, and poppler aborts when an allocation fails
		return "", fmt.Errorf("pdftotext crashed (%v); the PDF is probably too complex for the memory limit (PDFTOTEXT_MAX_MEMORY_BYTES)", exit)
	}
	return "", fmt.Errorf("pdftotext failed: %w", err)
}

// poppler runs the poppler tool bin with args until ctx ends; on Linux under an address-space
// limit of memory bytes and, unless maxFile is 0, a limit of maxFile bytes on each file it
// writes, past which it is killed by SIGXFSZ. The shell exits 125 when it cannot set them.
func poppler(ctx context.Context, bin string, memory, maxFile int64, stdin io.Reader, stdout io.Writer, args ...string) error {
	name := bin
	if runtime.GOOS == "linux" {
		// exec keeps the tool the process that a timeout kills. macOS does not enforce
		// RLIMIT_AS, so a dev run there goes without the memory limit; the image is Linux.
		// dash counts ulimit -f in 512-byte blocks.
		name, args = "/bin/sh", append([]string{"-c", `ulimit -S -v "$1" || exit 125; [ "$2" = 0 ] || ulimit -S -f "$2" || exit 125; shift 2; exec "$@"`, "sh",
			strconv.FormatInt(memory>>10, 10), strconv.FormatInt((maxFile+511)/512, 10), bin}, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout = stdin, stdout
	cmd.WaitDelay = time.Second // a child left holding stdout cannot stall Wait
	return cmd.Run()
}

func errTooMuchText(limit int64) error {
	return fmt.Errorf("the file holds more than %d bytes of text, the limit (MAX_EXTRACTED_TEXT_BYTES)", limit)
}

// cappedBuffer keeps up to max bytes; past that it calls full and fails every write.
type cappedBuffer struct {
	buf  bytes.Buffer
	max  int64
	over bool
	full func()
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.over || int64(c.buf.Len()+len(p)) > c.max {
		c.over = true
		c.full()
		return 0, errors.New("output over the limit")
	}
	return c.buf.Write(p)
}

// htmlText keeps the text of the body: block elements become line breaks (paragraph-like
// ones blank lines), and non-content elements are dropped.
func htmlText(s string, im *images) (string, error) {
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
			case "img": // only embedded ones: a linked image is never fetched
				for _, a := range n.Attr {
					if a.Key != "src" || a.Namespace != "" {
						continue
					}
					if data, ok := dataURI(a.Val); ok {
						b.WriteString(im.add(data))
					}
				}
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

// normalize takes text already NFKC-normalized with invisible characters removed. It fixes
// Latin look-alikes in Cyrillic words, collapses spaces, drops repeated page headers and
// footers (pages are split by form feeds), and leaves at most one blank line in a row.
func normalize(s string) string {
	s = outsideMarkers(s, fixHomoglyphs) // an id's lone "a" next to a Cyrillic word must stay Latin
	lines := strings.Split(spaceRun.ReplaceAllString(s, " "), "\n")
	for i, l := range lines {
		lines[i] = strings.Trim(l, " ") // not \f, which splits pages
	}
	s = dropHeadersFooters(strings.Join(lines, "\n"))
	return strings.TrimSpace(blankLines.ReplaceAllString(s, "\n\n"))
}

// dropHeadersFooters removes lines that sit within the top or bottom headerLines non-blank
// lines of at least half the pages (and of 3 or more), either word for word or as a page
// counter: the same line but for one number that moves with the page ("Страница 3 из 10",
// "- 7 -"). A numbered heading that does not keep pace with the pages ("Статья 4.") stays.
// ponytail: a heading numbered exactly one per page looks like a counter and is dropped;
// tell them apart by position or font if real documents do that.
func dropHeadersFooters(s string) string {
	pages := strings.Split(s, "\f")
	for len(pages) > 1 && strings.TrimSpace(pages[len(pages)-1]) == "" {
		pages = pages[:len(pages)-1] // pdftotext ends every page, the last one too, with \f
	}
	if len(pages) < 3 {
		return strings.Join(pages, "\n")
	}
	lines := make([][]string, len(pages))
	edges := make([]map[int]bool, len(pages)) // per page: indexes of its edge lines
	onPages := map[string]map[int]bool{}      // signature → the pages it is at an edge of
	for p, page := range pages {
		lines[p] = strings.Split(page, "\n")
		var nonBlank []int
		for i, l := range lines[p] {
			// A line of markers alone, a PDF page's Images, is neither header nor footer.
			if strings.Trim(Marker.ReplaceAllString(l, ""), " ") != "" {
				nonBlank = append(nonBlank, i)
			}
		}
		edges[p] = map[int]bool{}
		for j, i := range nonBlank {
			if j < headerLines || j >= len(nonBlank)-headerLines {
				edges[p][i] = true
				for _, sig := range signatures(lines[p][i], p) {
					if onPages[sig] == nil {
						onPages[sig] = map[int]bool{}
					}
					onPages[sig][p] = true
				}
			}
		}
	}
	repeated := func(l string, p int) bool {
		for _, sig := range signatures(l, p) {
			if n := len(onPages[sig]); n >= 3 && 2*n >= len(pages) {
				return true
			}
		}
		return false
	}
	out := make([]string, len(pages))
	for p := range pages {
		var kept []string
		for i, l := range lines[p] {
			if edges[p][i] && repeated(l, p) {
				continue
			}
			kept = append(kept, l)
		}
		out[p] = strings.Join(kept, "\n")
	}
	return strings.Join(out, "\n")
}

// signatures are what a line on page p is compared by: the line itself, and for each number
// in it the line with that number swapped for its offset from p, which a page counter keeps.
func signatures(l string, p int) []string {
	sigs := []string{l}
	for _, loc := range digitRun.FindAllStringIndex(l, -1) {
		if n, err := strconv.Atoi(l[loc[0]:loc[1]]); err == nil {
			sigs = append(sigs, fmt.Sprintf("%s\x00%d\x00%s", l[:loc[0]], n-p, l[loc[1]:]))
		}
	}
	return sigs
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
