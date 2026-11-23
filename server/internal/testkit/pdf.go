package testkit

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// NeedPdftotext skips the test when poppler's pdftotext is not on PATH.
func NeedPdftotext(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext (poppler-utils) is not on PATH; install it to run the PDF tests")
	}
}

// FakePdftotext writes a pdftotext that runs the sh script, and returns a PATH value that
// finds it first. Start long-running commands with exec, so killing the fake kills them.
func FakePdftotext(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("testkit: writing the fake pdftotext: %v", err)
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// PDF returns a minimal PDF with one page per element of pages, each line of a page set in
// Helvetica. Lines must be ASCII. Content streams are deflated, so a huge page stays small.
func PDF(t *testing.T, pages ...string) []byte {
	t.Helper()
	esc := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
	objs := []string{"<</Type/Catalog/Pages 2 0 R>>", "", "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>"}
	var kids []string
	for _, page := range pages {
		var content bytes.Buffer
		zw := zlib.NewWriter(&content)
		fmt.Fprint(zw, "BT /F1 12 Tf 14 TL 72 720 Td")
		for _, l := range strings.Split(page, "\n") {
			fmt.Fprintf(zw, " (%s) Tj T*", esc.Replace(l))
		}
		fmt.Fprint(zw, " ET")
		if err := zw.Close(); err != nil {
			t.Fatalf("testkit: building pdf: %v", err)
		}
		n := len(objs) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", n))
		objs = append(objs,
			fmt.Sprintf("<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Resources<</Font<</F1 3 0 R>>>>/Contents %d 0 R>>", n+1),
			fmt.Sprintf("<</Length %d/Filter/FlateDecode>>stream\n%s\nendstream", content.Len(), content.Bytes()))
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
