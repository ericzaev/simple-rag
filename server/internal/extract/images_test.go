package extract_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"rag-assistant/server/internal/extract"
	"rag-assistant/server/internal/testkit"
)

// unzip returns every part of a zip by name.
func unzip(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = b
	}
	return out
}

// byData finds the Image holding data.
func byData(images []extract.Image, data []byte) (extract.Image, bool) {
	for _, img := range images {
		if bytes.Equal(img.Data, data) {
			return img, true
		}
	}
	return extract.Image{}, false
}

func TestExtract_PDDSignsDocxKeepsEveryImageAsAMarkerWhereItStood(t *testing.T) {
	data := fixture(t, "pdd-signs.docx")
	parts := unzip(t, data)
	doc := string(parts["word/document.xml"])
	rels := map[string]string{}
	for _, m := range regexp.MustCompile(`<Relationship Id="([^"]+)" Type="[^"]+/image" Target="([^"]+)"`).FindAllStringSubmatch(string(parts["word/_rels/document.xml.rels"]), -1) {
		rels[m[1]] = path.Join("word", m[2])
	}
	refs := func(re string) []string {
		var out []string
		for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(doc, -1) {
			out = append(out, rels[m[1]])
		}
		return out
	}
	blips, vml := refs(`<a:blip r:embed="([^"]+)"`), refs(`<v:imagedata r:id="([^"]+)"`)
	// 349 drawings (346 inline, 3 anchored) hold 383 DrawingML images; 49 of them sit in
	// groups whose VML fallback refers to the same images again.
	if len(blips) != 383 || len(vml) != 49 || strings.Count(doc, "<w:drawing ") != 349 {
		t.Fatalf("the fixture should hold 383 a:blip in 349 drawings and 49 v:imagedata, has %d, %d, %d", len(blips), strings.Count(doc, "<w:drawing "), len(vml))
	}
	media := map[string]bool{}
	for _, p := range slices.Concat(blips, vml) {
		media[p] = true
	}
	if len(media) != 383 {
		t.Fatalf("the references should name 383 distinct images, name %d", len(media))
	}

	got, err := extract.Extract(t.Context(), "pdd-signs.docx", data, limits)
	if err != nil {
		t.Fatal(err)
	}
	// Every referenced image, DrawingML and VML alike, is an Image with its marker in the text.
	if len(got.Images) != len(media) {
		t.Errorf("want %d Images, got %d", len(media), len(got.Images))
	}
	for p := range media {
		img, ok := byData(got.Images, parts[p])
		if !ok {
			t.Errorf("%s is not among the Images", p)
			continue
		}
		if !strings.Contains(got.Text, extract.MarkerOf(img.ID)) {
			t.Errorf("%s has no marker in the text", p)
		}
		if img.Width <= 0 || img.Height <= 0 || len(img.SHA256) != 32 || img.MIME != map[string]string{".png": "image/png", ".jpeg": "image/jpeg"}[path.Ext(p)] {
			t.Errorf("%s: want its type, size and hash, got %s %dx%d", p, img.MIME, img.Width, img.Height)
		}
	}
	// Each a:blip once, the VML fallback not again.
	if n := len(extract.Marker.FindAllString(got.Text, -1)); n != 383 {
		t.Errorf("want 383 markers, got %d", n)
	}
	if !slices.Equal(extract.ImageIDs(got.Text), ids(got.Images)) {
		t.Error("Images come in the order of their first marker")
	}

	// The marker stands where the image was: sign 1.13's image follows its caption.
	sign113, _ := byData(got.Images, parts[rels["rId24"]])
	if !strings.Contains(got.Text, "1.13 Крутой спуск\n"+extract.MarkerOf(sign113.ID)+"\n") {
		i := strings.Index(got.Text, "1.13 ")
		t.Errorf("want sign 1.13's marker on the line after its caption, got:\n%s", got.Text[i:i+200])
	}

	// The ids come from the bytes: extracting again gives the same text.
	again, err := extract.Extract(t.Context(), "copy.docx", data, limits)
	if err != nil || again.Text != got.Text {
		t.Errorf("extracting again should give the same markers: %v", err)
	}
}

func ids(images []extract.Image) []uuid.UUID {
	out := []uuid.UUID{}
	for _, img := range images {
		out = append(out, img.ID)
	}
	return out
}

func TestExtract_DocxImagesBecomeMarkersInDrawingMLAndLegacyVML(t *testing.T) {
	sign21, sign22, logo := testkit.PNG(t, 3, 2, 1), testkit.PNG(t, 4, 4, 2), testkit.PNG(t, 1, 1, 3)
	emf := []byte("\x01\x00\x00\x00\x6c\x00\x00\x00 EMF image")
	drawing := func(rel string) string {
		return `<w:r><w:drawing><a:graphic><a:graphicData><a:blip r:embed="` + rel + `"/></a:graphicData></a:graphic></w:drawing></w:r>`
	}
	docx := testkit.Docx(t,
		`<w:p><w:r><w:t>Знак 2.1</w:t></w:r>`+drawing("rId1")+`</w:p>`+
			`<w:p><w:r><w:pict><v:shape><v:imagedata r:id="rId2" o:title="sign"/></v:shape></w:pict></w:r><w:r><w:t>Знак 2.2</w:t></w:r></w:p>`+
			`<w:p>`+drawing("rId1")+drawing("rId3")+drawing("rId4")+`<w:r><w:drawing><a:blip r:link="rId5"/></w:drawing></w:r><w:r><w:t>Логотип</w:t></w:r></w:p>`+
			`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>2.1</w:t></w:r></w:p></w:tc><w:tc><w:p>`+drawing("rId6")+`</w:p></w:tc></w:tr></w:tbl>`,
		map[string][]byte{
			"word/_rels/document.xml.rels": []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
				`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/>` +
				`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image2.png"/>` +
				`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image3.emf"/>` +
				`<Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="/word/media/logo.png"/>` +
				`<Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="http://example.com/x.png" TargetMode="External"/>` +
				`<Relationship Id="rId6" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/copy.png"/>` +
				`</Relationships>`),
			"word/media/image1.png": sign21, "word/media/image2.png": sign22, "word/media/image3.emf": emf,
			"word/media/logo.png": logo, "word/media/copy.png": sign21,
		})
	got, err := extract.Extract(t.Context(), "signs.docx", docx, limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 3 {
		t.Fatalf("want 3 Images (two signs and the logo; the EMF, the linked file and the copy are not new), got %d", len(got.Images))
	}
	m := func(i int) string { return extract.MarkerOf(got.Images[i].ID) }
	want := "Знак 2.1 " + m(0) + "\n" + m(1) + " Знак 2.2\n" + m(0) + " " + m(2) + " Логотип\n2.1 | " + m(0)
	if got.Text != want {
		t.Errorf("got:\n%s\n\nwant:\n%s", got.Text, want)
	}
	if got.Images[0].MIME != "image/png" || got.Images[0].Width != 3 || got.Images[0].Height != 2 || !bytes.Equal(got.Images[1].Data, sign22) {
		t.Errorf("want each Image's bytes, type and size, got %+v", got.Images[0])
	}
}

func TestExtract_Base64ImagesInMarkdownAndHTMLBecomeMarkers(t *testing.T) {
	brick, stop := testkit.PNG(t, 2, 2, 10), testkit.PNG(t, 5, 3, 11)
	b64 := base64.StdEncoding.EncodeToString
	md := fmt.Sprintf("# Знаки\n\nЗнак 3.1\n\n![Въезд запрещён](data:image/png;base64,%s)\n\nЗнак 2.5 ![](data:image/png;base64,%s \"Стоп\") и снова ![x](data:image/jpeg;base64,%s)\n\n"+
		"![текст](data:text/plain;base64,%s) ![веб](https://example.com/a.png)",
		b64(brick), b64(stop), b64(brick), b64([]byte("not an image")))
	got, err := extract.Extract(t.Context(), "signs.md", []byte(md), limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 2 {
		t.Fatalf("want the two images (the third is the first again, by its bytes), got %d Images", len(got.Images))
	}
	mBrick, mStop := extract.MarkerOf(got.Images[0].ID), extract.MarkerOf(got.Images[1].ID)
	if want := "# Знаки\n\nЗнак 3.1\n\n" + mBrick + "\n\nЗнак 2.5 " + mStop + " и снова " + mBrick + "\n\n![веб](https://example.com/a.png)"; got.Text != want {
		t.Errorf("want markers in place of the base64 images, a non-image dropped, links kept; got:\n%s\n\nwant:\n%s", got.Text, want)
	}

	html := fmt.Sprintf(`<html><body><p>Знак 2.5 <img alt="стоп" src="data:image/png;base64,%s"> «Движение без остановки запрещено»</p>`+
		`<p><img src="https://example.com/a.png"><img src='data:image/svg+xml;base64,%s'>Конец</p></body></html>`, b64(stop), b64([]byte(`<svg onload="alert(1)"/>`)))
	got, err = extract.Extract(t.Context(), "signs.html", []byte(html), limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 1 || got.Images[0].Width != 5 || got.Text != "Знак 2.5 "+extract.MarkerOf(got.Images[0].ID)+" «Движение без остановки запрещено»\n\nКонец" {
		t.Errorf("want the embedded png as a marker, the linked and the svg image left out, got %d Images:\n%s", len(got.Images), got.Text)
	}
}

func TestExtract_MarkersSurviveLatinLookAlikeFixingNextToCyrillicWords(t *testing.T) {
	// Find an image whose id ends in a lone "a" or "c" (…-1234a5), which a look-alike fix
	// next to a Cyrillic word would turn Cyrillic and so break the marker.
	lone := regexp.MustCompile(`[0-9][ac][0-9]*$`)
	for seed := range 5000 {
		img := "![](data:image/png;base64," + base64.StdEncoding.EncodeToString(testkit.PNG(t, 1, 1, seed)) + ")"
		latin, err := extract.Extract(t.Context(), "a.md", []byte(img), limits)
		if err != nil {
			t.Fatal(err)
		}
		id := latin.Images[0].ID
		if !lone.MatchString(id.String()) {
			continue
		}
		got, err := extract.Extract(t.Context(), "a.md", []byte("Знак "+img+" Конец"), limits)
		if err != nil || got.Text != "Знак "+extract.MarkerOf(id)+" Конец" || len(got.Images) != 1 {
			t.Errorf("the marker of %s was changed: %q, %v", id, got.Text, err)
		}
		return
	}
	t.Fatal("no id ending in a lone a or c among 5000 images")
}

func TestExtract_DocxImagesCountTowardsTheUnpackLimit(t *testing.T) {
	big := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64<<10)...) // zips small, unpacks past the limit
	docx := testkit.Docx(t, `<w:p><w:r><w:drawing><a:blip r:embed="rId1"/></w:drawing></w:r></w:p>`, map[string][]byte{
		"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="image" Target="media/a.png"/></Relationships>`),
		"word/media/a.png":             big,
	})
	small := limits
	small.MaxUnzipped = int64(len(big)) / 2
	if _, err := extract.Extract(t.Context(), "big.docx", docx, small); err == nil || !strings.Contains(err.Error(), "MAX_UNZIPPED_BYTES") {
		t.Errorf("want the unpack limit to cover images, got %v", err)
	}
}

func TestExtract_DocxImagesInTrackedDeletionsAreLeftOut(t *testing.T) {
	kept, deleted := testkit.PNG(t, 2, 2, 41), testkit.PNG(t, 2, 2, 42)
	drawing := func(rel string) string {
		return `<w:r><w:drawing><a:blip r:embed="` + rel + `"/></w:drawing></w:r>`
	}
	docx := testkit.Docx(t,
		`<w:p><w:r><w:t>Схема</w:t></w:r><w:del w:id="1">`+drawing("rId2")+`<w:r><w:delText>старая</w:delText></w:r></w:del>`+
			`<w:moveFrom w:id="2">`+drawing("rId2")+`</w:moveFrom><w:moveTo w:id="3">`+drawing("rId1")+`</w:moveTo></w:p>`,
		map[string][]byte{
			"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
				`<Relationship Id="rId1" Type="image" Target="media/kept.png"/><Relationship Id="rId2" Type="image" Target="media/deleted.png"/></Relationships>`),
			"word/media/kept.png": kept, "word/media/deleted.png": deleted,
		})
	got, err := extract.Extract(t.Context(), "tracked.docx", docx, limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 1 || !bytes.Equal(got.Images[0].Data, kept) || got.Text != "Схема "+extract.MarkerOf(got.Images[0].ID) {
		t.Errorf("want only the image moved to, not the deleted or moved-from ones, got %d Images: %q", len(got.Images), got.Text)
	}
}

func TestExtract_MarkerShapedTextFromTheFileIsNeverTakenForAnImage(t *testing.T) {
	foreign := "![](image:3fa85f64-5717-4562-b3fc-2c963f66afa6)"
	fullwidth := "！［］（image：3fa85f64-5717-4562-b3fc-2c963f66afa6）" // NFKC turns it into a marker
	for name, data := range map[string][]byte{
		"a.txt":  []byte("Знак " + foreign + " и " + fullwidth),
		"a.md":   []byte("Знак " + foreign + " и " + fullwidth),
		"a.csv":  []byte("Знак,Картинка\n1.13," + foreign),
		"a.html": []byte("<p>Знак &#33;[](image:3fa85f64-5717-4562-b3fc-2c963f66afa6) и " + foreign + "</p>"),
		"a.docx": testkit.Docx(t, `<w:p><w:r><w:t>Знак `+foreign+`</w:t></w:r></w:p>`),
	} {
		got, err := extract.Extract(t.Context(), name, data, limits)
		if err != nil {
			t.Fatal(err)
		}
		if extract.Marker.MatchString(got.Text) || len(got.Images) != 0 || !strings.Contains(got.Text, "3fa85f64-5717-4562-b3fc-2c963f66afa6") {
			t.Errorf("%s: marker-shaped text should stay text but not be a marker: %q", name, got.Text)
		}
	}
	if got := extract.Disarm("Знак " + foreign); extract.Marker.MatchString(got) || !strings.HasPrefix(got, "Знак ![](image") {
		t.Errorf("raw text is disarmed the same way, got %q", got)
	}
}

func TestExtract_Base64ImageWrappedOverLinesInMarkdownBecomesAMarker(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(testkit.PNG(t, 3, 3, 51))
	var wrapped strings.Builder
	for i := 0; i < len(data); i += 16 {
		wrapped.WriteString(data[i:min(i+16, len(data))] + "\r\n  ")
	}
	got, err := extract.Extract(t.Context(), "a.md", []byte("Знак 1.13\n\n![спуск](data:image/png;base64,"+wrapped.String()+")\n\nКонец"), limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 1 || got.Text != "Знак 1.13\n\n"+extract.MarkerOf(got.Images[0].ID)+"\n\nКонец" {
		t.Errorf("want the wrapped base64 as one marker and no base64 left, got %d Images: %q", len(got.Images), got.Text)
	}
}

// img is a PDF image of one color, w×h pixels shown at its pixel size, at the left margin.
func img(w, h int, r, g, b byte) testkit.PDFImage {
	return testkit.PDFImage{W: w, H: h, RGB: [3]byte{r, g, b}, X: 72, Y: 100, DW: w, DH: h}
}

// pdfMarkers returns text with each marker swapped for #n, n the index of its Image.
func pdfMarkers(t *testing.T, got extract.Result) string {
	t.Helper()
	return extract.Marker.ReplaceAllStringFunc(got.Text, func(m string) string {
		id := uuid.MustParse(extract.Marker.FindStringSubmatch(m)[1])
		return fmt.Sprintf("#%d", slices.IndexFunc(got.Images, func(i extract.Image) bool { return i.ID == id }))
	})
}

func TestExtract_PDFImagesGoAtTheEndOfTheirPageInOrderAndDecorativeOnesAreSkipped(t *testing.T) {
	testkit.NeedPdftotext(t)
	logo := testkit.PDFImage{W: 120, H: 60, RGB: [3]byte{9, 9, 9}, X: 480, Y: 730, DW: 60, DH: 30}
	scan := testkit.PDFImage{W: 306, H: 396, RGB: [3]byte{200, 200, 200}, DW: 612, DH: 792}
	pdf := testkit.PDFPages(t,
		testkit.PDFPage{Text: "ACME Regulation\nChapter one\nFirst body\nACME Ltd\nPage 1 of 4", Images: []testkit.PDFImage{logo, img(100, 80, 255, 0, 0), img(50, 50, 0, 255, 0)}},
		testkit.PDFPage{Text: "ACME Regulation\nChapter two\nSecond body\nACME Ltd\nPage 2 of 4", Images: []testkit.PDFImage{logo, img(10, 10, 1, 2, 3), img(400, 4, 1, 2, 4)}},
		testkit.PDFPage{Text: "ACME Regulation\nChapter three\nThird body\nACME Ltd\nPage 3 of 4", Images: []testkit.PDFImage{logo, scan}},
		testkit.PDFPage{Text: "ACME Regulation\nChapter four\nFourth body\nACME Ltd\nPage 4 of 4", Images: []testkit.PDFImage{img(100, 80, 255, 0, 0), logo, img(60, 60, 0, 0, 255)}},
	)
	got, err := extract.Extract(t.Context(), "regulation.pdf", pdf, limits)
	if err != nil || got.ImagesErr != nil || got.ImagesDropped != 0 {
		t.Fatalf("got %v, images: %v, dropped %d", err, got.ImagesErr, got.ImagesDropped)
	}
	// The logo on every page, the tiny ones on page 2 and the page-sized scan on page 3 are
	// gone; the red image on pages 1 and 4 is one Image with a marker on each. The markers
	// after the two-line footer do not keep it from being dropped.
	want := "Chapter one\nFirst body\n\n#0 #1\n\nChapter two\nSecond body\n\nChapter three\nThird body\n\nChapter four\nFourth body\n\n#0 #2"
	if s := pdfMarkers(t, got); s != want {
		t.Errorf("got:\n%s\n\nwant:\n%s", s, want)
	}
	if len(got.Images) != 3 || got.Images[0].MIME != "image/png" || got.Images[0].Width != 100 || got.Images[0].Height != 80 {
		t.Errorf("want 3 png Images, the first 100×80, got %+v", got.Images)
	}
}

func TestExtract_PDFImageWithAMaskIsOneTransparentImage(t *testing.T) {
	testkit.NeedPdftotext(t)
	for name, set := range map[string]func(*testkit.PDFImage){
		"a soft mask":      func(i *testkit.PDFImage) { i.SMask = true },
		"an explicit mask": func(i *testkit.PDFImage) { i.Mask = true },
	} {
		t.Run(name, func(t *testing.T) {
			masked := img(80, 60, 0, 128, 0)
			set(&masked)
			got, err := extract.Extract(t.Context(), "masked.pdf", testkit.PDFPages(t, testkit.PDFPage{Text: "Sign 2.1", Images: []testkit.PDFImage{masked}}), limits)
			if err != nil || got.ImagesErr != nil {
				t.Fatal(err, got.ImagesErr)
			}
			if s := pdfMarkers(t, got); s != "Sign 2.1\n\n#0" || len(got.Images) != 1 || got.Images[0].MIME != "image/png" {
				t.Fatalf("want one png Image for the image and its mask, got %q and %+v", s, got.Images)
			}
			pic, err := png.Decode(bytes.NewReader(got.Images[0].Data))
			if err != nil {
				t.Fatal(err)
			}
			// The mask makes the left half transparent.
			left := color.NRGBAModel.Convert(pic.At(5, 30)).(color.NRGBA)
			right := color.NRGBAModel.Convert(pic.At(75, 30)).(color.NRGBA)
			if left.A != 0 || right != (color.NRGBA{0, 128, 0, 255}) {
				t.Errorf("want the left half transparent and the right opaque green, got %v and %v", left, right)
			}
			if sum := sha256.Sum256(got.Images[0].Data); got.Images[0].ID != uuid.NewSHA1(uuid.Nil, sum[:]) {
				t.Errorf("the id should come from the composited PNG")
			}
		})
	}
}

func TestExtract_PDFImageDrawnTwiceOnAPageHasOneMarkerThere(t *testing.T) {
	testkit.NeedPdftotext(t)
	twice := img(60, 60, 1, 0, 0)
	elsewhere := twice
	elsewhere.Y = 400
	got, err := extract.Extract(t.Context(), "twice.pdf", testkit.PDFPages(t, testkit.PDFPage{Text: "Sign 2.1", Images: []testkit.PDFImage{twice, elsewhere}}), limits)
	if s := pdfMarkers(t, got); err != nil || s != "Sign 2.1\n\n#0" {
		t.Errorf("want one marker, got %q, %v", s, err)
	}
}

func TestExtract_PDFMadeOnlyOfPageSizedImagesStillNeedsOCR(t *testing.T) {
	testkit.NeedPdftotext(t)
	scan := testkit.PDFImage{W: 306, H: 396, RGB: [3]byte{200, 200, 200}, DW: 612, DH: 792}
	for name, pdf := range map[string][]byte{
		"scan.pdf":   fixture(t, "scan.pdf"),
		"images.pdf": testkit.PDFPages(t, testkit.PDFPage{Images: []testkit.PDFImage{scan, img(100, 100, 1, 1, 1)}}),
	} {
		if _, err := extract.Extract(t.Context(), name, pdf, limits); err == nil || !strings.Contains(err.Error(), "OCR is not supported") {
			t.Errorf("%s: want a no-OCR reason, got %v", name, err)
		}
	}
}

func TestExtract_PDFImagesPastACapAreDroppedAndCountedOnce(t *testing.T) {
	testkit.NeedPdftotext(t)
	pdf := testkit.PDFPages(t,
		testkit.PDFPage{Text: "One", Images: []testkit.PDFImage{img(60, 60, 1, 0, 0), img(60, 60, 2, 0, 0)}},
		testkit.PDFPage{Text: "Two", Images: []testkit.PDFImage{img(60, 60, 1, 0, 0), img(60, 60, 3, 0, 0), img(60, 60, 4, 0, 0), img(60, 60, 3, 0, 0)}},
	)
	few := limits
	few.MaxPDFImages = 2
	got, err := extract.Extract(t.Context(), "many.pdf", pdf, few)
	if err != nil {
		t.Fatal(err)
	}
	// An Image already kept still gets its marker past the cap; one dropped twice counts once.
	if s := pdfMarkers(t, got); s != "One\n\n#0 #1\n\nTwo\n\n#0" || got.ImagesDropped != 2 {
		t.Errorf("want the first 2 Images and 2 dropped, got %q, %d dropped", s, got.ImagesDropped)
	}

	noise := func(seed byte) testkit.PDFImage {
		i := img(200, 200, seed, 0, 0)
		i.Noise = true
		return i
	}
	pdf = testkit.PDFPages(t, testkit.PDFPage{Text: "One", Images: []testkit.PDFImage{noise(1), noise(2), noise(3)}})
	got, err = extract.Extract(t.Context(), "big.pdf", pdf, limits)
	if err != nil || len(got.Images) != 3 {
		t.Fatalf("want 3 Images, got %d, %v", len(got.Images), err)
	}
	small := limits
	small.MaxPDFImageBytes = int64(len(got.Images[0].Data) + len(got.Images[1].Data) + 10)
	got, err = extract.Extract(t.Context(), "big.pdf", pdf, small)
	if err != nil || len(got.Images) != 2 || got.ImagesDropped != 1 {
		t.Errorf("want the Images within the byte cap and the rest dropped, got %d Images, %d dropped, %v", len(got.Images), got.ImagesDropped, err)
	}
}

// watchPdfimages puts a pdfimages on PATH that runs the real one, and returns a func failing
// t if any run left more than max bytes of images in its output dir.
func watchPdfimages(t *testing.T) func(max int) {
	t.Helper()
	real, _ := exec.LookPath("pdfimages")
	written := filepath.Join(t.TempDir(), "written")
	t.Setenv("PATH", testkit.FakePoppler(t, "pdfimages", fmt.Sprintf(
		`%q "$@"; s=$?; for a; do last=$a; done; cat "$(dirname "$last")"/i-* 2>/dev/null | wc -c >> %q; exit $s`, real, written)))
	return func(max int) {
		t.Helper()
		log, _ := os.ReadFile(written)
		for _, n := range strings.Fields(string(log)) {
			if b, _ := strconv.Atoi(n); b > max {
				t.Errorf("pdfimages wrote %d bytes, past %d", b, max)
			}
		}
	}
}

func TestExtract_PdfimagesWritesNoMoreThanTwiceTheImageByteCap(t *testing.T) {
	testkit.NeedPdftotext(t)
	checkWritten := watchPdfimages(t)
	var pages []testkit.PDFPage
	for p := range 30 {
		photo := img(64, 64, byte(p), 7, 7)
		photo.Noise = true // does not compress, so every drawing costs its full size
		pages = append(pages, testkit.PDFPage{Text: fmt.Sprintf("Page %c", 'A'+p), Images: []testkit.PDFImage{photo}})
	}
	small := limits
	small.MaxPDFImageBytes = 50 << 10
	got, err := extract.Extract(t.Context(), "drawn.pdf", testkit.PDFPages(t, pages...), small)
	if err != nil || got.ImagesErr != nil || !strings.Contains(got.Text, "Page A") || !strings.Contains(got.Text, "Page ^") {
		t.Fatalf("want every page's text, got %q, %v, %v", got.Text, got.ImagesErr, err)
	}
	checkWritten(2 * 50 << 10)
	if len(got.Images) == 0 || len(got.Images)+got.ImagesDropped != 30 {
		t.Errorf("want the Images of the first pages and the rest dropped, got %d Images, %d dropped", len(got.Images), got.ImagesDropped)
	}
}

func TestExtract_PDFJPEGsAreBoundByTheirStreamsNotTheirPixels(t *testing.T) {
	testkit.NeedPdftotext(t)
	checkWritten := watchPdfimages(t)
	var pages []testkit.PDFPage
	for p := range 4 {
		photo := img(300, 300, byte(40*p), 100, 200) // 270 KB of pixels, a 2 KB JPEG
		photo.JPEG = true
		pages = append(pages, testkit.PDFPage{Text: fmt.Sprintf("Photo %d", p+1), Images: []testkit.PDFImage{photo}})
	}
	small := limits
	small.MaxPDFImageBytes = 100 << 10 // a write bound of 200 KB: no photo's pixels fit, all their streams do
	got, err := extract.Extract(t.Context(), "photos.pdf", testkit.PDFPages(t, pages...), small)
	if err != nil || got.ImagesErr != nil {
		t.Fatal(err, got.ImagesErr)
	}
	if len(got.Images) != 4 || got.ImagesDropped != 0 || got.Images[0].MIME != "image/jpeg" {
		t.Errorf("want all 4 JPEGs as Images, got %d, %d dropped", len(got.Images), got.ImagesDropped)
	}
	checkWritten(2 * 100 << 10)
}

func TestExtract_PDFCMYKJPEGsAreBoundByTheirStreams(t *testing.T) {
	testkit.NeedPdftotext(t)
	checkWritten := watchPdfimages(t)
	var pages []testkit.PDFPage
	for p := range 3 {
		photo := img(400, 300, 0, 0, 0)                      // 360 KB of pixels, a 6 KB JPEG
		photo.CMYK = append(fixture(t, "cmyk.jpg"), byte(p)) // a byte after its end: another image
		pages = append(pages, testkit.PDFPage{Text: fmt.Sprintf("Photo %d", p+1), Images: []testkit.PDFImage{photo}})
	}
	small := limits
	small.MaxPDFImageBytes = 100 << 10 // a write bound of 200 KB
	got, err := extract.Extract(t.Context(), "cmyk.pdf", testkit.PDFPages(t, pages...), small)
	if err != nil || got.ImagesErr != nil {
		t.Fatal(err, got.ImagesErr)
	}
	if len(got.Images) != 3 || got.ImagesDropped != 0 || got.Images[0].MIME != "image/jpeg" {
		t.Errorf("want all 3 CMYK JPEGs as Images, got %d, %d dropped", len(got.Images), got.ImagesDropped)
	}
	checkWritten(2 * 100 << 10)
}

func TestExtract_PdfimagesWritingPastTheBoundIsKilledAndEarlierImagesKept(t *testing.T) {
	testkit.NeedPdftotext(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp) // where pdfimages writes, watched below
	photo := img(64, 64, 9, 9, 9)
	photo.JPEG = true
	bomb := img(64, 64, 1, 1, 1) // listed at its deflated size, written at 64 MB
	bomb.JPEG, bomb.Pad = true, 64<<20
	pdf := testkit.PDFPages(t,
		testkit.PDFPage{Text: "Photo", Images: []testkit.PDFImage{photo}},
		testkit.PDFPage{Text: "Bomb", Images: []testkit.PDFImage{bomb, bomb, bomb, bomb}},
	)
	var peak atomic.Int64
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			var n int64
			filepath.WalkDir(tmp, func(_ string, d fs.DirEntry, _ error) error {
				if info, err := d.Info(); err == nil && !d.IsDir() {
					n += info.Size()
				}
				return nil
			})
			if n > peak.Load() {
				peak.Store(n)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	small := limits
	small.MaxPDFImageBytes = 1 << 20 // a write bound of 2 MB
	got, err := extract.Extract(t.Context(), "bomb.pdf", pdf, small)
	close(done)
	if err != nil || !strings.HasPrefix(got.Text, "Photo\n\n") || !strings.HasSuffix(got.Text, "Bomb") {
		t.Fatalf("want the text kept, got %q, %v", got.Text, err)
	}
	if len(got.Images) != 1 || got.ImagesDropped != 1 || got.ImagesErr == nil || !strings.Contains(got.ImagesErr.Error(), "pdfimages wrote more than 2097152 bytes") {
		t.Errorf("want the photo kept, the bomb dropped and why, got %d Images, %d dropped, %v", len(got.Images), got.ImagesDropped, got.ImagesErr)
	}
	// It is stopped near the bound, give or take the 10ms between looks, not at 256 MB.
	if p := peak.Load(); p > 2<<20+32<<20 {
		t.Errorf("pdfimages wrote up to %d bytes", p)
	}
}

func TestExtract_PDFImageDroppedPastACapAndPastTheBoundCountsOnce(t *testing.T) {
	testkit.NeedPdftotext(t)
	a, b := img(64, 64, 1, 2, 3), img(64, 64, 4, 5, 6)
	a.Noise, b.Noise = true, true // about 12 KB each as PNG, 17 KB as estimated
	pdf := testkit.PDFPages(t,
		testkit.PDFPage{Text: "One", Images: []testkit.PDFImage{a, b}},
		testkit.PDFPage{Text: "Two", Images: []testkit.PDFImage{b}}, // past the 40 KB bound
	)
	few := limits
	few.MaxPDFImages, few.MaxPDFImageBytes = 1, 20<<10
	got, err := extract.Extract(t.Context(), "twice.pdf", pdf, few)
	if s := pdfMarkers(t, got); err != nil || s != "One\n\n#0\n\nTwo" || got.ImagesDropped != 1 {
		t.Errorf("want a kept and b dropped once, got %q, %d dropped, %v", s, got.ImagesDropped, err)
	}
}

func TestExtract_PDFInlineImageIsAnImage(t *testing.T) {
	testkit.NeedPdftotext(t)
	inline := img(60, 60, 0, 128, 0)
	inline.Inline = true
	got, err := extract.Extract(t.Context(), "inline.pdf", testkit.PDFPages(t, testkit.PDFPage{Text: "Sign 2.1", Images: []testkit.PDFImage{inline}}), limits)
	if err != nil || got.ImagesErr != nil {
		t.Fatal(err, got.ImagesErr)
	}
	if s := pdfMarkers(t, got); s != "Sign 2.1\n\n#0" || len(got.Images) != 1 {
		t.Errorf("want the inline image as an Image, got %q and %d Images", s, len(got.Images))
	}
}

func TestExtract_FailingOrHungPdfimagesKeepsTheTextWithoutImages(t *testing.T) {
	testkit.NeedPdftotext(t)
	pdf := testkit.PDFPages(t, testkit.PDFPage{Text: "Sign 2.1", Images: []testkit.PDFImage{img(60, 60, 1, 0, 0)}})
	short := limits
	short.PDFTimeout = time.Second
	for name, script := range map[string]string{
		"a broken image stream": "echo 'Syntax Error: broken image stream' >&2; exit 99",
		"a hung pdfimages":      "exec sleep 30",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PATH", testkit.FakePoppler(t, "pdfimages", script))
			start := time.Now()
			got, err := extract.Extract(t.Context(), "sign.pdf", pdf, short)
			if err != nil || got.Text != "Sign 2.1" || len(got.Images) != 0 || got.ImagesErr == nil {
				t.Errorf("want the text without Images and why, got %q, %d Images, %v, %v", got.Text, len(got.Images), got.ImagesErr, err)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("the timeout should stop it quickly, took %v", d)
			}
		})
	}

	// pdftotext and pdfimages share one PDFTOTEXT_TIMEOUT: what pdftotext takes, images lose.
	t.Setenv("PATH", testkit.FakePdftotext(t, `sleep 1.5; printf 'Sign 2.1\n\f'`))
	t.Setenv("PATH", testkit.FakePoppler(t, "pdfimages", "exec sleep 30"))
	shared := limits
	shared.PDFTimeout = 2 * time.Second
	start := time.Now()
	got, err := extract.Extract(t.Context(), "sign.pdf", pdf, shared)
	if err != nil || got.Text != "Sign 2.1" || got.ImagesErr == nil ||
		!strings.Contains(got.ImagesErr.Error(), "of PDFTOTEXT_TIMEOUT (2s) left after pdftotext") {
		t.Errorf("want the text and a timeout naming the limit, got %q, %v, %v", got.Text, got.ImagesErr, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("text and images together should stop at the timeout, took %v", d)
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(2*time.Second, cancel) // after the slow pdftotext, while pdfimages hangs
	if _, err := extract.Extract(ctx, "sign.pdf", pdf, limits); !errors.Is(err, context.Canceled) {
		t.Errorf("the job's context ending is returned as such, so the job is retried: %v", err)
	}
}

func TestExtract_WithoutPdfinfoNothingIsPageSizedButImagesAreKept(t *testing.T) {
	testkit.NeedPdftotext(t)
	t.Setenv("PATH", testkit.FakePoppler(t, "pdfinfo", "exit 1"))
	scan := testkit.PDFImage{W: 306, H: 396, RGB: [3]byte{200, 200, 200}, DW: 612, DH: 792}
	pdf := testkit.PDFPages(t, testkit.PDFPage{Text: "Sign 2.1", Images: []testkit.PDFImage{img(60, 60, 1, 0, 0), scan}})
	got, err := extract.Extract(t.Context(), "sign.pdf", pdf, limits)
	if err != nil || got.ImagesErr != nil || len(got.Images) != 2 {
		t.Errorf("want both Images, the page-sized rule skipped, got %d Images, %v, %v", len(got.Images), got.ImagesErr, err)
	}
}
