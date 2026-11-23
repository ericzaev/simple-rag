package extract_test

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/encoding/charmap"
	unicode16 "golang.org/x/text/encoding/unicode"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/testkit"
)

const unzipLimit = 64 << 20

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestExtract_EachFormatGivesItsNormalizedText(t *testing.T) {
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
			got, err := extract.Extract(c.file, c.data, unzipLimit)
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
	data := fixture(t, "pdd-signs.docx")
	got, err := extract.Extract("pdd-signs.docx", data, unzipLimit)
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
	bomb := testkit.Docx(t, `<w:p><w:r><w:t>`+strings.Repeat("a", 2<<20)+`</w:t></w:r></w:p>`)
	if len(bomb) > 64<<10 {
		t.Fatalf("the bomb should be small, is %d bytes", len(bomb))
	}
	_, err := extract.Extract("bomb.docx", bomb, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "unpacks to more than 1048576 bytes") {
		t.Errorf("want a zip bomb error naming the limit, got %v", err)
	}
	if _, err := extract.Extract("bomb.docx", bomb, 4<<20); err != nil {
		t.Errorf("under a higher limit the same file extracts: %v", err)
	}
}

func TestExtract_BrokenAndUnsupportedFilesFail(t *testing.T) {
	if _, err := extract.Extract("broken.docx", []byte("not a zip"), unzipLimit); err == nil || !strings.Contains(err.Error(), "not a valid docx") {
		t.Errorf("broken docx: %v", err)
	}
	// UTF-16 without a BOM passes as UTF-8 full of NULs, which Postgres cannot store.
	noBOM, _ := unicode16.UTF16(unicode16.LittleEndian, unicode16.IgnoreBOM).NewEncoder().Bytes([]byte("Sign 2.1"))
	for name, data := range map[string][]byte{"nobom.txt": noBOM, "nul.csv": []byte("a,b\n1,\x002\n")} {
		if _, err := extract.Extract(name, data, unzipLimit); err == nil || !strings.Contains(err.Error(), "NUL characters") {
			t.Errorf("%s: want a NUL error, got %v", name, err)
		}
	}
	if _, err := extract.Extract("scan.pdf", []byte("%PDF-1.7"), unzipLimit); err == nil {
		t.Error("pdf is not supported yet")
	}
	for name, want := range map[string]bool{"a.txt": true, "B.MD": true, "c.html": true, "c.htm": true, "d.csv": true, "e.docx": true, "f.pdf": false, "g.doc": false, "noext": false} {
		if extract.Supported(name) != want {
			t.Errorf("Supported(%q) should be %v", name, want)
		}
	}
}
