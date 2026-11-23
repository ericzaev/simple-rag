package extract

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"image"
	_ "image/gif" // registers the decoders image.DecodeConfig reads sizes with
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// Image is an image found in a file. Its marker, MarkerOf(ID), stands where it was in the text.
type Image struct {
	// ID is derived from the bytes alone, so the same image keeps its id, and its marker,
	// whenever the file is extracted again.
	ID            uuid.UUID
	MIME          string // sniffed from the bytes; one of the types browsers show (see shown)
	Data          []byte
	SHA256        []byte
	Width, Height int // 0 when unknown (webp and bmp sizes are not read)
}

// Marker matches an Image marker, `![](image:<id>)`; group 1 is the id.
var Marker = regexp.MustCompile(`!\[\]\(image:([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\)`)

// MarkerOf is the marker of the Image id.
func MarkerOf(id uuid.UUID) string { return "![](image:" + id.String() + ")" }

// ImageIDs returns the ids of the markers in text, each once, in order of first appearance.
func ImageIDs(text string) []uuid.UUID {
	out := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	for _, m := range Marker.FindAllStringSubmatch(text, -1) {
		if id := uuid.MustParse(m[1]); !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// shown are the image types a browser displays and that are safe to serve as themselves.
// Others (EMF and WMF from Word, TIFF, SVG, which can carry script) are left out, marker and all.
var shown = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/bmp": true}

// images collects the Images of one file, each once.
type images struct {
	list []Image
	seen map[uuid.UUID]bool
}

// add keeps data as an Image and returns its marker padded with spaces, so markers in a row
// stay apart; "" when data is not an image browsers show.
func (im *images) add(data []byte) string {
	mime := http.DetectContentType(data)
	if !shown[mime] {
		return ""
	}
	sum := sha256.Sum256(data)
	id := uuid.NewSHA1(uuid.Nil, sum[:])
	if !im.seen[id] {
		if im.seen == nil {
			im.seen = map[uuid.UUID]bool{}
		}
		im.seen[id] = true
		img := Image{ID: id, MIME: mime, Data: data, SHA256: sum[:]}
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			img.Width, img.Height = cfg.Width, cfg.Height
		}
		im.list = append(im.list, img)
	}
	return " " + MarkerOf(id) + " "
}

// referenced returns the Images whose markers are still in text: normalizing can drop some,
// with the repeated header lines they sat on.
func (im *images) referenced(text string) []Image {
	in := map[uuid.UUID]bool{}
	for _, id := range ImageIDs(text) {
		in[id] = true
	}
	out := []Image{}
	for _, img := range im.list {
		if in[img.ID] {
			out = append(out, img)
		}
	}
	return out
}

// dataURI is the payload of a base64 data: URI, or false for any other URI.
func dataURI(uri string) ([]byte, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(uri), "data:")
	if !ok {
		return nil, false
	}
	meta, payload, ok := strings.Cut(rest, ",")
	if !ok || !strings.HasSuffix(strings.ToLower(meta), ";base64") {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload), ""))
	return b, err == nil
}

// mdDataImage is a markdown image whose source is a data: URI, which may be wrapped over
// lines, with an optional title.
var mdDataImage = regexp.MustCompile(`!\[[^\]\n]*\]\(\s*<?(data:[^)\s>]*(?:\s+[A-Za-z0-9+/=]+)*)>?(?:\s+"[^"\n]*")?\s*\)`)

// mdText swaps markdown images embedded as base64 data: URIs for markers. One that is not a
// image browsers show is dropped, so its base64 never reaches the text.
func mdText(s string, im *images) string {
	return mdDataImage.ReplaceAllStringFunc(s, func(m string) string {
		data, ok := dataURI(mdDataImage.FindStringSubmatch(m)[1])
		if !ok {
			return ""
		}
		return im.add(data)
	})
}

// outsideMarkers applies f to the text between markers, leaving the markers as they are.
func outsideMarkers(s string, f func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range Marker.FindAllStringIndex(s, -1) {
		b.WriteString(f(s[last:m[0]]))
		b.WriteString(s[m[0]:m[1]])
		last = m[1]
	}
	b.WriteString(f(s[last:]))
	return b.String()
}

// relTargets maps the relationship ids of word/document.xml to the zip parts they point at;
// external targets (linked files) are left out.
func relTargets(rels []byte) map[string]string {
	var doc struct {
		Rels []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
			Mode   string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	_ = xml.Unmarshal(rels, &doc) // damaged relationships only cost the images
	out := map[string]string{}
	for _, r := range doc.Rels {
		if r.Mode == "External" {
			continue
		}
		if abs, ok := strings.CutPrefix(r.Target, "/"); ok {
			out[r.ID] = abs
		} else {
			out[r.ID] = path.Join("word", r.Target)
		}
	}
	return out
}

// Disarm breaks every marker in text, so marker-shaped text from a source (or typed into a
// raw-text Document) is never taken for an Image: `![](image:<id>)` becomes `![](image :<id>)`.
func Disarm(text string) string { return disarm(text, nil) }

// disarm is Disarm sparing the markers of the Images in keep, the ones the file really holds.
func disarm(text string, keep map[uuid.UUID]bool) string {
	return Marker.ReplaceAllStringFunc(text, func(m string) string {
		if keep[uuid.MustParse(Marker.FindStringSubmatch(m)[1])] {
			return m
		}
		return strings.Replace(m, "(image:", "(image :", 1)
	})
}
