package extract_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode"

	"golang.org/x/text/encoding/charmap"
	unicode16 "golang.org/x/text/encoding/unicode"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/testkit"
)

var limits = extract.Limits{MaxUnzipped: 64 << 20, MaxText: 64 << 20, PDFTimeout: time.Minute, PDFMemory: 1 << 30, MaxPDFImages: 1000, MaxPDFImageBytes: 256 << 20}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestExtract_EachFormatGivesItsNormalizedText(t *testing.T) {
	ctx := t.Context()
	cp1251, _ := charmap.Windows1251.NewEncoder().String("Знак 2.1 «Главная дорога»")
	utf16le, _ := unicode16.UTF16(unicode16.LittleEndian, unicode16.UseBOM).NewEncoder().Bytes([]byte("Знак 2.1 «Главная дорога»"))
	utf16be, _ := unicode16.UTF16(unicode16.BigEndian, unicode16.UseBOM).NewEncoder().Bytes([]byte("Знак\n2.1"))
	if !bytes.HasPrefix(utf16le, []byte{0xFF, 0xFE}) {
		t.Fatalf("the UTF-16 LE fixture starts with its BOM: % x", utf16le[:4])
	}
	cases := []struct {
		name string
		file string
		data []byte
		want string
	}{
		{"md is kept as text, NFKC-normalized", "notes.md", fixture(t, "notes.md"),
			"# Правила стоянки\n\nСтоянка запрещена ближе 5 м от перекрёстка.\n\n- Знак 3.27 «Остановка запрещена»\n- Знак 3.28 «Стоянка запрещена»\n\nШтраф: fixed 10 МРП."},
		{"html loses markup, scripts and head; blocks become lines", "page.html", fixture(t, "page.html"),
			"Дорожные знаки\n\nЗнак 1.1 «Железнодорожный переезд со шлагбаумом».\n\nПервый\nВторой\n\nСтрока\nс переносом"},
		{"csv rows become header: value lines, delimiter sniffed", "fines.csv", fixture(t, "fines.csv"),
			"Статья: 1; Нарушение: Превышение скорости; Штраф: 5 МРП\nСтатья: 2; Нарушение: Проезд на красный; повторно; Штраф: 15 МРП"},
		{"lines repeated at the top and bottom of pages are dropped, the same line mid-page is kept", "regulation.txt", fixture(t, "regulation.txt"),
			"Глава 1. Общие положения\n\nНастоящий регламент устанавливает порядок.\n\nГлава 2. Права\n\nООО «Ромашка» — Регламент\n\n" +
				"Работник имеет право на отпуск.\nРаботник получает зарплату.\n\nГлава 3. Обязанности\n\nРаботник обязан соблюдать регламент.\n\n" +
				"Глава 4. Ответственность\n\nЗа нарушение налагается взыскание."},
		{"Latin look-alikes inside Cyrillic words become Cyrillic, Latin words stay", "mixed.txt",
			[]byte("Приближение ĸ переезду, сĸорость 60 km/h, TOYOTA Camry, SMSка, Ok, Cтоянка, c ним"),
			"Приближение к переезду, скорость 60 km/h, TOYOTA Camry, SMSка, Ok, Стоянка, с ним"},
		{"a lone capital Latin letter next to Cyrillic words stays Latin", "categories.txt",
			[]byte("права категории B, категории C1 и витамин C"), "права категории B, категории C1 и витамин C"},
		{"html inline tags inside a word do not split it", "inline.html",
			[]byte("<p><b>ТОВАР</b>ы и <i>мех</i>а</p>"), "ТОВАРы и меха"},
		{"text that is not UTF-8 is read as Windows-1251", "old.txt", []byte(cp1251), "Знак 2.1 «Главная дорога»"},
		{"UTF-16 LE with a BOM (Notepad's Unicode) is decoded", "notepad.txt", utf16le, "Знак 2.1 «Главная дорога»"},
		{"UTF-16 BE with a BOM is decoded", "be.csv", utf16be, "Знак: 2.1"},
		{"docx: runs, tabs, breaks and tables; deleted text, field codes, fallbacks and headers are left out", "small.docx", testkit.Docx(t,
			`<w:p><w:r><w:t>Знак</w:t></w:r><w:r><w:t xml:space="preserve"> 1.1</w:t></w:r><w:r><w:tab/><w:t>Переезд</w:t></w:r></w:p>`+
				`<w:p><w:r><w:t>Строка</w:t><w:br/><w:t>вторая</w:t></w:r></w:p>`+
				`<w:p><w:r><w:delText>удалено</w:delText><w:instrText>PAGE</w:instrText></w:r></w:p>`+
				`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Код</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Знак</w:t></w:r></w:p><w:p><w:r><w:t>дорожный</w:t></w:r></w:p></w:tc></w:tr>`+
				`<w:tr><w:tc><w:p><w:r><w:t>2.1</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Главная дорога</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`+
				`<w:p><w:r><mc:AlternateContent><mc:Choice Requires="wps"><w:t>Надпись</w:t></mc:Choice><mc:Fallback><w:t>Надпись</w:t></mc:Fallback></mc:AlternateContent></w:r></w:p>`),
			"Знак 1.1 Переезд\nСтрока\nвторая\n\nКод | Знак дорожный\n2.1 | Главная дорога\n\nНадпись"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := extract.Extract(ctx, c.file, c.data, limits)
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != c.want {
				t.Errorf("got:\n%s\n\nwant:\n%s", got.Text, c.want)
			}
		})
	}
}

func TestExtract_PDDSignsDocxGivesCleanCyrillicText(t *testing.T) {
	ctx := t.Context()
	data := fixture(t, "pdd-signs.docx")
	got, err := extract.Extract(ctx, "pdd-signs.docx", data, limits)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ПРЕДУПРЕЖДАЮЩИЕ ЗНАКИ",
		"1.1 Железнодорожный переезд со шлагбаумом",
		"1.4.1 Приближение к железнодорожному переезду",
		"1.10 Выезд на набережную",
		"1.15 Скользкая дорога",
	} {
		if !strings.Contains(got.Text, want) {
			t.Errorf("missing %q", want)
		}
	}

	// All 136 Latin ĸ became Cyrillic к: none is left and none was dropped.
	raw := documentXML(t, data)
	if n := strings.Count(raw, "ĸ"); n != 136 {
		t.Fatalf("the fixture should hold 136 ĸ, has %d", n)
	}
	if n := strings.Count(got.Text, "ĸ"); n != 0 {
		t.Errorf("%d ĸ left", n)
	}
	if got, want := strings.Count(got.Text, "к"), strings.Count(raw, "к")+136; got != want {
		t.Errorf("want %d к (the fixture's own plus 136), got %d", want, got)
	}
	for _, w := range strings.FieldsFunc(got.Text, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if strings.ContainsFunc(w, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) &&
			strings.ContainsFunc(w, func(r rune) bool { return unicode.Is(unicode.Latin, r) }) {
			t.Errorf("a Cyrillic word still holds Latin letters: %q", w)
		}
	}
	if strings.Contains(got.Text, "  ") || strings.Contains(got.Text, "\n\n\n") {
		t.Error("runs of spaces and of blank lines are collapsed")
	}
}

func documentXML(t *testing.T, docx []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(docx), int64(len(docx)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExtract_DocxUnpackingPastTheLimitFailsWithAReason(t *testing.T) {
	ctx := t.Context()
	bomb := testkit.Docx(t, `<w:p><w:r><w:t>`+strings.Repeat("a", 2<<20)+`</w:t></w:r></w:p>`)
	if len(bomb) > 64<<10 {
		t.Fatalf("the bomb should be small, is %d bytes", len(bomb))
	}
	small := limits
	small.MaxUnzipped = 1 << 20
	_, err := extract.Extract(ctx, "bomb.docx", bomb, small)
	if err == nil || !strings.Contains(err.Error(), "unpacks to more than 1048576 bytes") {
		t.Errorf("want a zip bomb error naming the limit, got %v", err)
	}
	small.MaxUnzipped = 4 << 20
	if _, err := extract.Extract(ctx, "bomb.docx", bomb, small); err != nil {
		t.Errorf("under a higher limit the same file extracts: %v", err)
	}
}

func TestExtract_BrokenAndUnsupportedFilesFail(t *testing.T) {
	ctx := t.Context()
	if _, err := extract.Extract(ctx, "broken.docx", []byte("not a zip"), limits); err == nil || !strings.Contains(err.Error(), "not a valid docx") {
		t.Errorf("broken docx: %v", err)
	}
	// UTF-16 without a BOM passes as UTF-8 full of NULs, which Postgres cannot store.
	noBOM, _ := unicode16.UTF16(unicode16.LittleEndian, unicode16.IgnoreBOM).NewEncoder().Bytes([]byte("Sign 2.1"))
	for name, data := range map[string][]byte{"nobom.txt": noBOM, "nul.csv": []byte("a,b\n1,\x002\n")} {
		if _, err := extract.Extract(ctx, name, data, limits); err == nil || !strings.Contains(err.Error(), "NUL characters") {
			t.Errorf("%s: want a NUL error, got %v", name, err)
		}
	}
	for name, want := range map[string]bool{"a.txt": true, "B.MD": true, "c.html": true, "c.htm": true, "d.csv": true, "e.docx": true, "f.PDF": true, "g.doc": false, "noext": false} {
		if extract.Supported(name) != want {
			t.Errorf("Supported(%q) should be %v", name, want)
		}
	}
}

func TestExtract_PDFTextIsExtractedByPdftotextAndNormalized(t *testing.T) {
	testkit.NeedPdftotext(t)
	ctx := t.Context()
	cases := []struct{ name, file, want string }{
		{"a text PDF keeps its lines; Latin ĸ in a Cyrillic word becomes к", "rules.pdf",
			"Правила стоянки\nСтоянка запрещена ближе 5 м от перекрёстка. Знак 3.28 «Стоянка запрещена» действует до\n" +
				"ближайшего перекрёстка.\nСкорость в жилой зоне — не более 20 км/ч.\nШтраф: 10 МРП."},
		{"the header and the page-numbered footer repeated on every page are dropped", "regulation.pdf",
			"Глава 1. Общие положения\nНастоящий регламент устанавливает порядок работы.\n\n" +
				"Глава 2. Права\nРаботник имеет право на отпуск.\n\n" +
				"Глава 3. Обязанности\nРаботник обязан соблюдать регламент."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := extract.Extract(ctx, c.file, fixture(t, c.file), limits)
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != c.want {
				t.Errorf("got:\n%s\n\nwant:\n%s", got.Text, c.want)
			}
		})
	}
}

func TestExtract_PDFWithoutTextOrBrokenFailsWithAReason(t *testing.T) {
	testkit.NeedPdftotext(t)
	ctx := t.Context()
	_, err := extract.Extract(ctx, "scan.pdf", fixture(t, "scan.pdf"), limits)
	if err == nil || !strings.Contains(err.Error(), "OCR is not supported") {
		t.Errorf("a scanned PDF: want a no-OCR reason, got %v", err)
	}
	// A scan stamped with page numbers has a text layer; dropping them as footers leaves
	// nothing, which indexing reports as such, not as a missing text layer.
	if got, err := extract.Extract(ctx, "stamped.pdf", testkit.PDF(t, "1", "2", "3", "4"), limits); err != nil || got.Text != "" {
		t.Errorf("a PDF of page numbers only: want empty text, got %q, %v", got.Text, err)
	}
	_, err = extract.Extract(ctx, "broken.pdf", []byte("%PDF-1.7 not really"), limits)
	if err == nil || !strings.Contains(err.Error(), "not a valid PDF") {
		t.Errorf("a broken PDF: want a reason, got %v", err)
	}
}

func TestExtract_PageCountersAreDroppedAndNumberedHeadingsKept(t *testing.T) {
	cases := []struct {
		name  string
		pages [][2]string // the first and the last line of each page
		want  string
	}{
		{"headings numbered apart from the pages stay",
			[][2]string{{"Статья 1.", "Знак 1.13"}, {"Статья 3.", "Знак 1.15"}, {"Статья 4.", "Знак 1.16"}, {"Статья 6.", "Знак 1.20"}},
			"Статья 1.|Знак 1.13|Статья 3.|Знак 1.15|Статья 4.|Знак 1.16|Статья 6.|Знак 1.20"},
		{"Страница N из 4 is dropped",
			[][2]string{{"Введение", "Страница 1 из 4"}, {"Права", "Страница 2 из 4"}, {"Обязанности", "Страница 3 из 4"}, {"Ответственность", "Страница 4 из 4"}},
			"Введение|Права|Обязанности|Ответственность"},
		{"a bare page number counting from 5 is dropped",
			[][2]string{{"Один", "5"}, {"Два", "6"}, {"Три", "7"}, {"Четыре", "8"}},
			"Один|Два|Три|Четыре"},
		{"- N - is dropped on the pages that have it",
			[][2]string{{"Один", "- 1 -"}, {"Два", "- 2 -"}, {"Три", "- 3 -"}, {"Четыре", "Конец"}},
			"Один|Два|Три|Четыре|Конец"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b strings.Builder
			for _, p := range c.pages {
				fmt.Fprintf(&b, "%s\nТекст страницы.\n%s\n\f", p[0], p[1])
			}
			got, err := extract.Extract(t.Context(), "pages.txt", []byte(b.String()), limits)
			if err != nil {
				t.Fatal(err)
			}
			var edges []string
			for _, l := range strings.Split(got.Text, "\n") {
				if l != "Текст страницы." && l != "" {
					edges = append(edges, l)
				}
			}
			if strings.Join(edges, "|") != c.want {
				t.Errorf("got the edge lines %q, want %q", strings.Join(edges, "|"), c.want)
			}
		})
	}
}

func TestExtract_AHeaderOnExactlyHalfThePagesIsDropped(t *testing.T) {
	var b strings.Builder
	for p := range 6 {
		if p%2 == 0 {
			b.WriteString("Регламент\n")
		}
		fmt.Fprintf(&b, "Пункт %c.\nТекст страницы.\n\f", 'А'+p) // pdftotext ends the last page with \f too
	}
	got, err := extract.Extract(t.Context(), "half.txt", []byte(b.String()), limits)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Text, "Регламент") || !strings.Contains(got.Text, "Пункт Е.") {
		t.Errorf("a header on 3 of 6 pages is dropped, the body kept:\n%s", got.Text)
	}
}

func TestExtract_HungPdftotextIsKilledOnTimeoutAndOnCancel(t *testing.T) {
	t.Setenv("PATH", testkit.FakePdftotext(t, "exec sleep 30"))
	pdf := fixture(t, "rules.pdf")

	short := limits
	short.PDFTimeout = 200 * time.Millisecond
	start := time.Now()
	_, err := extract.Extract(t.Context(), "hung.pdf", pdf, short)
	if err == nil || !strings.Contains(err.Error(), "did not finish within 200ms") || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("want a permanent timeout reason naming the limit, got %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the timeout should stop it quickly, took %v", d)
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	start = time.Now()
	_, err = extract.Extract(ctx, "hung.pdf", pdf, limits)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled context is returned as such, so the job can be retried: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("cancelling should stop it quickly, took %v", d)
	}
}

func TestExtract_PdftotextOutputPastTheTextLimitFails(t *testing.T) {
	t.Setenv("PATH", testkit.FakePdftotext(t, "exec yes 'Знак 2.1'"))
	small := limits
	small.MaxText = 1 << 20
	start := time.Now()
	_, err := extract.Extract(t.Context(), "huge.pdf", fixture(t, "rules.pdf"), small)
	if err == nil || !strings.Contains(err.Error(), "more than 1048576 bytes of text, the limit (MAX_EXTRACTED_TEXT_BYTES)") {
		t.Errorf("want an output limit reason, got %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the limit should stop it at once, took %v", d)
	}
	if _, err := extract.Extract(t.Context(), "big.txt", bytes.Repeat([]byte("a"), 1<<20+1), small); err == nil || !strings.Contains(err.Error(), "MAX_EXTRACTED_TEXT_BYTES") {
		t.Errorf("the text limit holds for every format, got %v", err)
	}
}

func TestExtract_PdftotextRunsUnderTheMemoryLimitAndACrashSaysSo(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Setenv("PATH", testkit.FakePdftotext(t, "ulimit -v")) // prints the limit it runs under, in KiB
		got, err := extract.Extract(t.Context(), "limited.pdf", fixture(t, "rules.pdf"), limits)
		if err != nil || got.Text != "1048576" {
			t.Errorf("want pdftotext limited to 1 GiB of address space, got %q, %v", got.Text, err)
		}
	}
	t.Setenv("PATH", testkit.FakePdftotext(t, "kill -ABRT $$")) // what poppler does when an allocation fails
	_, err := extract.Extract(t.Context(), "complex.pdf", fixture(t, "rules.pdf"), limits)
	if err == nil || !strings.Contains(err.Error(), "too complex for the memory limit (PDFTOTEXT_MAX_MEMORY_BYTES)") {
		t.Errorf("want a memory reason, got %v", err)
	}
}

func TestExtract_MissingPdftotextFailsWithAReason(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := extract.Extract(t.Context(), "rules.pdf", fixture(t, "rules.pdf"), limits)
	if err == nil || !strings.Contains(err.Error(), "pdftotext (poppler-utils) is not installed on the server") {
		t.Errorf("want an Admin-readable reason, got %v", err)
	}
}
