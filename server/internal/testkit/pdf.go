package testkit

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// NeedPdftotext skips the test when poppler's pdftotext and pdfimages are not on PATH.
func NeedPdftotext(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pdftotext", "pdfimages", "pdfinfo"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s (poppler-utils) is not on PATH; install it to run the PDF tests", tool)
		}
	}
}

// FakePoppler writes a poppler tool named tool (pdftotext, pdfimages) that runs the sh script,
// and returns a PATH value that finds it first. Start long-running commands with exec, so
// killing the fake kills them.
func FakePoppler(t *testing.T, tool, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("testkit: writing the fake %s: %v", tool, err)
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// FakePdftotext is FakePoppler for pdftotext.
func FakePdftotext(t *testing.T, script string) string { return FakePoppler(t, "pdftotext", script) }

// PDFPage is a page of PDFPages: lines of Helvetica text, then its images drawn in order.
type PDFPage struct {
	Text   string
	Images []PDFImage
}

// PDFImage is a W×H raster of one RGB color, drawn with its lower left corner at X,Y and
// shown DW×DH points large (a page is 612×792).
//   - SMask gives it a soft mask, Mask an explicit 1-bit /Mask: either makes its left half
//     transparent.
//   - Noise makes its pixels random bytes seeded by RGB, which do not compress.
//   - JPEG makes it a DCT (JPEG) stream; Pad then appends that many zero bytes to the JPEG and
//     deflates the stream over DCT, so pdfimages lists it small and writes it large.
//   - CMYK makes it a DeviceCMYK DCT stream holding those bytes, W×H.
//   - Inline makes it an inline image in the page's content (uncompressed, so RGB must not
//     spell "EI").
type PDFImage struct {
	W, H         int
	RGB          [3]byte
	X, Y, DW, DH int
	SMask, Mask  bool
	Noise        bool
	JPEG         bool
	Pad          int
	CMYK         []byte
	Inline       bool
}

// pixels are img's RGB samples.
func (img PDFImage) pixels() []byte {
	if !img.Noise {
		return bytes.Repeat(img.RGB[:], img.W*img.H)
	}
	b := make([]byte, img.W*img.H*3)
	var seed [32]byte
	copy(seed[:], img.RGB[:])
	rand.NewChaCha8(seed).Read(b)
	return b
}

// PDF returns a minimal PDF with one page per element of pages, each line of a page set in
// Helvetica. Lines must be ASCII. Content streams are deflated, so a huge page stays small.
func PDF(t *testing.T, pages ...string) []byte {
	t.Helper()
	ps := make([]PDFPage, len(pages))
	for i, p := range pages {
		ps[i].Text = p
	}
	return PDFPages(t, ps...)
}

// PDFPages is PDF with images. Equal PDFImages are one object, drawn wherever they are.
func PDFPages(t *testing.T, pages ...PDFPage) []byte {
	t.Helper()
	esc := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
	objs := []string{"<</Type/Catalog/Pages 2 0 R>>", "", "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>"}
	deflate := func(b []byte) []byte {
		var out bytes.Buffer
		zw := zlib.NewWriter(&out)
		zw.Write(b)
		if err := zw.Close(); err != nil {
			t.Fatalf("testkit: building pdf: %v", err)
		}
		return out.Bytes()
	}
	stream := func(dict string, data []byte) string {
		z := deflate(data)
		return fmt.Sprintf("<<%s/Length %d/Filter/FlateDecode>>stream\n%s\nendstream", dict, len(z), z)
	}
	var kids []string
	drawn := map[string]int{} // object numbers of the images, by what they are
	for _, page := range pages {
		var content, xobjects strings.Builder
		content.WriteString("BT /F1 12 Tf 14 TL 72 720 Td")
		for _, l := range strings.Split(page.Text, "\n") {
			fmt.Fprintf(&content, " (%s) Tj T*", esc.Replace(l))
		}
		content.WriteString(" ET")
		for i, img := range page.Images {
			if img.Inline {
				fmt.Fprintf(&content, " q %d 0 0 %d %d %d cm BI /W %d /H %d /CS /RGB /BPC 8 ID\n%s\nEI Q", img.DW, img.DH, img.X, img.Y, img.W, img.H, img.pixels())
				continue
			}
			what := img
			what.X, what.Y, what.DW, what.DH = 0, 0, 0, 0
			key := fmt.Sprintf("%v", what)
			if _, ok := drawn[key]; !ok {
				drawn[key] = imageObject(t, img, &objs, stream)
			}
			fmt.Fprintf(&xobjects, "/Im%d %d 0 R", i, drawn[key])
			fmt.Fprintf(&content, " q %d 0 0 %d %d %d cm /Im%d Do Q", img.DW, img.DH, img.X, img.Y, i)
		}
		n := len(objs) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", n))
		objs = append(objs,
			fmt.Sprintf("<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Resources<</Font<</F1 3 0 R>>/XObject<<%s>>>>/Contents %d 0 R>>", xobjects.String(), n+1),
			stream("", []byte(content.String())))
	}
	objs[1] = fmt.Sprintf("<</Type/Pages/Kids[%s]/Count %d>>", strings.Join(kids, " "), len(pages))

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// imageObject appends img's objects to objs and returns its object number.
func imageObject(t *testing.T, img PDFImage, objs *[]string, stream func(dict string, data []byte) string) int {
	t.Helper()
	add := func(o string) int { *objs = append(*objs, o); return len(*objs) }
	mask := ""
	switch {
	case img.SMask:
		var alpha []byte
		for range img.H {
			alpha = append(append(alpha, make([]byte, img.W/2)...), bytes.Repeat([]byte{0xFF}, img.W-img.W/2)...)
		}
		mask = fmt.Sprintf("/SMask %d 0 R", add(stream(fmt.Sprintf("/Type/XObject/Subtype/Image/Width %d/Height %d/ColorSpace/DeviceGray/BitsPerComponent 8", img.W, img.H), alpha)))
	case img.Mask:
		row := make([]byte, (img.W+7)/8) // a 1 masks out
		for x := range img.W / 2 {
			row[x/8] |= 0x80 >> (x % 8)
		}
		mask = fmt.Sprintf("/Mask %d 0 R", add(stream(fmt.Sprintf("/Type/XObject/Subtype/Image/Width %d/Height %d/ImageMask true/BitsPerComponent 1", img.W, img.H), bytes.Repeat(row, img.H))))
	}
	dict := fmt.Sprintf("/Type/XObject/Subtype/Image/Width %d/Height %d/ColorSpace/DeviceRGB/BitsPerComponent 8%s", img.W, img.H, mask)
	switch {
	case img.CMYK != nil:
		dict = strings.Replace(dict, "DeviceRGB", "DeviceCMYK", 1)
		return add(fmt.Sprintf("<<%s/Length %d/Filter/DCTDecode>>stream\n%s\nendstream", dict, len(img.CMYK), img.CMYK))
	case img.JPEG:
		m := image.NewRGBA(image.Rect(0, 0, img.W, img.H))
		for i, px := 0, img.pixels(); i < img.W*img.H; i++ {
			copy(m.Pix[4*i:], px[3*i:3*i+3])
			m.Pix[4*i+3] = 0xFF
		}
		var j bytes.Buffer
		if err := jpeg.Encode(&j, m, nil); err != nil {
			t.Fatalf("testkit: encoding jpeg: %v", err)
		}
		if img.Pad > 0 {
			return add(strings.Replace(stream(dict, append(j.Bytes(), make([]byte, img.Pad)...)), "/Filter/FlateDecode", "/Filter[/FlateDecode/DCTDecode]", 1))
		}
		return add(fmt.Sprintf("<<%s/Length %d/Filter/DCTDecode>>stream\n%s\nendstream", dict, j.Len(), j.Bytes()))
	}
	return add(stream(dict, img.pixels()))
}
