package extract_test

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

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
