package extract

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Decorative images a PDF's Images leave out: tiny ones (rules, bullets, icons) under
// minImageSide pixels or minImagePoints points (half an inch) shown on either side, and
// page-sized ones (scanned pages) shown over pageSized of their page's area.
const (
	minImageSide   = 48
	minImagePoints = 36
	pageSized      = 0.85
)

// maxMaskedPixels bounds the images composited with their masks, which takes about 8 bytes
// a pixel in memory; a larger one is kept without its mask.
const maxMaskedPixels = 25 << 20

// pdfImages returns text, pdftotext's output of data, with the markers of the PDF's raster
// images added: each at the end of the page pdfimages finds it on, once a page, in the order
// it lists them. An image with a soft mask or an explicit /Mask becomes one RGBA PNG; a mask
// alone is never an Image. Decorative images are skipped: tiny and page-sized ones, and the
// same image on at least half the pages and 3 or more (a logo, as dropHeadersFooters drops
// repeated lines). Past limits.MaxPDFImages or limits.MaxPDFImageBytes new Images are dropped.
//
// pdfimages writes every image it lists, masks and tiny ones too, a file per drawing, before
// any of that is decided. What it writes is bounded by twice limits.MaxPDFImageBytes: it only
// runs over the first pages whose listed images, as estimated (see listedImages), fit, and it
// is killed when its files pass the bound anyway (a stream may hold more than it lists).
// Then the images written in full are kept, and the rest dropped.
//
// pdfimages and pdfinfo run with pdftotext's protections, until deadline, which pdftotext
// shared. The int counts the dropped Images, each once. The error says why extraction stopped
// short; the text is "" when it failed and im is left as it was. pdfinfo, which only feeds the
// page-sized rule, may fail without one.
func pdfImages(ctx context.Context, deadline time.Time, data []byte, text string, limits Limits, im *images) (string, int, error) {
	pdfimages, err := exec.LookPath("pdfimages")
	if err != nil {
		return "", 0, errors.New("pdfimages (poppler-utils) is not installed on the server")
	}
	left := time.Until(deadline).Round(time.Millisecond)
	if left <= 0 {
		return "", 0, fmt.Errorf("no time left after pdftotext, which took all of PDFTOTEXT_TIMEOUT (%v)", limits.PDFTimeout)
	}
	tctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	dir, err := os.MkdirTemp("", "pdfimages-")
	if err != nil {
		return "", 0, fmt.Errorf("making a temporary directory: %w", err)
	}
	defer os.RemoveAll(dir)
	in, outDir := filepath.Join(dir, "in.pdf"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return "", 0, fmt.Errorf("writing the PDF to a temporary file: %w", err)
	}
	if err := os.Mkdir(outDir, 0o700); err != nil {
		return "", 0, fmt.Errorf("making a temporary directory: %w", err)
	}
	bound := 2 * limits.MaxPDFImageBytes
	// run runs bin; with watch, it kills it once the files in outDir pass bound and says so.
	run := func(bin string, watch bool, args ...string) (out []byte, over bool, err error) {
		rctx, rcancel := context.WithCancel(tctx)
		defer rcancel()
		buf := &cappedBuffer{max: limits.MaxText, full: rcancel}
		var maxFile int64
		var passed atomic.Bool
		if watch {
			maxFile = bound
			done := make(chan struct{})
			defer close(done)
			go func() {
				t := time.NewTicker(10 * time.Millisecond)
				defer t.Stop()
				for {
					select {
					case <-done:
						return
					case <-t.C:
						if dirSize(outDir) > bound {
							passed.Store(true)
							rcancel()
							return
						}
					}
				}
			}()
		}
		err = poppler(rctx, bin, limits.PDFMemory, maxFile, nil, buf, args...)
		var exit *exec.ExitError
		switch {
		case err == nil:
			return buf.buf.Bytes(), false, nil
		case passed.Load() && tctx.Err() == nil:
			return nil, true, nil
		case errors.As(err, &exit) && signaled(exit, syscall.SIGXFSZ):
			return nil, true, nil // a file past bound, under ulimit -f on Linux
		case tctx.Err() != nil:
			return nil, false, fmt.Errorf("%s did not finish in the %v of PDFTOTEXT_TIMEOUT (%v) left after pdftotext", filepath.Base(bin), left, limits.PDFTimeout)
		}
		return nil, false, fmt.Errorf("%s failed: %w", filepath.Base(bin), err)
	}

	list, _, err := run(pdfimages, false, "-list", in)
	if err != nil {
		return "", 0, err
	}
	rows, err := listedImages(list)
	if err != nil {
		return "", 0, err
	}
	// The last page whose files, and all before, fit the bound as estimated.
	estimated, last := 0.0, 0
	for i, r := range rows {
		if estimated += r.est; estimated > float64(bound) {
			break
		}
		if i+1 == len(rows) || rows[i+1].page > r.page {
			last = r.page
		}
	}
	var pics []listedImage
	for _, r := range rows {
		if r.kind == "image" && r.w >= minImageSide && r.h >= minImageSide && r.xppi > 0 && r.yppi > 0 &&
			r.w*72/r.xppi >= minImagePoints && r.h*72/r.yppi >= minImagePoints {
			pics = append(pics, r)
		}
	}
	if len(pics) == 0 {
		return text, 0, nil
	}

	pageArea := map[int]float64{} // none when pdfinfo is missing or fails: nothing is page-sized
	if pdfinfo, err := exec.LookPath("pdfinfo"); err == nil {
		info, _, _ := run(pdfinfo, false, "-f", "1", "-l", strconv.Itoa(pics[len(pics)-1].page), in)
		for _, m := range pageSize.FindAllStringSubmatch(string(info), -1) {
			n, _ := strconv.Atoi(m[1])
			w, _ := strconv.ParseFloat(m[2], 64)
			h, _ := strconv.ParseFloat(m[3], 64)
			pageArea[n] = w * h
		}
	}
	byNum := map[int]string{} // i-007.png is image 7
	cutoff := len(rows)       // the first image not written in full
	var why error
	if last > 0 {
		_, over, err := run(pdfimages, true, "-j", "-png", "-l", strconv.Itoa(last), in, filepath.Join(outDir, "i"))
		if err != nil {
			return "", 0, err
		}
		files, err := os.ReadDir(outDir)
		if err != nil {
			return "", 0, fmt.Errorf("reading the extracted images: %w", err)
		}
		for _, f := range files {
			base, _, _ := strings.Cut(f.Name(), ".")
			if n, err := strconv.Atoi(strings.TrimPrefix(base, "i-")); err == nil {
				byNum[n] = filepath.Join(outDir, f.Name())
			}
		}
		if over {
			// pdfimages writes in list order: the last file may be partial.
			cutoff = -1
			for n := range byNum {
				cutoff = max(cutoff, n)
			}
			why = fmt.Errorf("pdfimages wrote more than %d bytes, twice the image byte cap, so the images it lists from number %d on are dropped", bound, cutoff)
		}
	}

	pages := strings.Split(text, "\f") // pdftotext ends every page, the last one too, with \f
	nPages := len(pages) - 1
	var shown []listedImage
	objSum := map[string][32]byte{} // what an object holds, by its written drawings
	onPages := map[[32]byte]map[int]bool{}
	for _, p := range pics {
		if area := pageArea[p.page]; p.page < 1 || p.page > nPages || area > 0 && p.w*72/p.xppi*p.h*72/p.yppi >= pageSized*area {
			continue // page-sized, or on a page pdftotext did not see
		}
		if p.page <= last && p.num < cutoff && p.maskNum < cutoff {
			if p.path = byNum[p.num]; p.path == "" {
				continue // a type pdfimages does not write
			}
			p.maskPath = byNum[p.maskNum]
			if err := p.hash(); err != nil {
				return "", 0, err
			}
			p.written = true
			if !strings.HasPrefix(p.obj, "[inline]") {
				objSum[p.obj] = p.sum
			}
		}
		// Drawings not written come after the written ones; one of an object written before
		// is known by its object.
		if sum, ok := objSum[p.obj]; ok || p.written {
			if p.written {
				sum = p.sum
			}
			if onPages[sum] == nil {
				onPages[sum] = map[int]bool{}
			}
			onPages[sum][p.page] = true
		}
		shown = append(shown, p)
	}

	markers := make([]string, len(pages))
	var adding images             // into im only once nothing can fail
	kept := map[[32]byte]string{} // markers by what was hashed
	dropped := map[string]bool{}  // by what was hashed, or by object when nothing was
	var size int64
	full := false
	for _, p := range shown {
		sum, known := p.sum, p.written
		if !known {
			// ponytail: not written, so only known by its object from a written drawing; a
			// logo in another object on each page past the bound counts as dropped there.
			sum, known = objSum[p.obj]
		}
		if !known {
			dropped[p.obj] = true
			continue
		}
		if n := len(onPages[sum]); n >= 3 && 2*n >= nPages {
			continue
		}
		m, ok := kept[sum]
		if !ok {
			if !p.written || full {
				dropped[string(sum[:])] = true
				continue
			}
			b, err := p.bytes()
			if err != nil {
				return "", 0, err
			}
			if full = len(adding.list) >= limits.MaxPDFImages || size+int64(len(b)) > limits.MaxPDFImageBytes; full {
				dropped[string(sum[:])] = true
				continue
			}
			if m = adding.add(b); m == "" {
				continue
			}
			size += int64(len(b))
			kept[sum] = m
		}
		if !strings.Contains(markers[p.page-1], m) {
			markers[p.page-1] += m
		}
	}
	for i, m := range markers {
		if m != "" {
			pages[i] += m + "\n" // its own line, which dropHeadersFooters leaves be
		}
	}
	*im = adding
	return strings.Join(pages, "\f"), len(dropped), why
}

// signaled reports whether the process exit describes was killed by sig.
func signaled(exit *exec.ExitError, sig syscall.Signal) bool {
	ws, ok := exit.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == sig
}

// dirSize is the bytes of the files in dir.
func dirSize(dir string) int64 {
	files, _ := os.ReadDir(dir)
	var n int64
	for _, f := range files {
		if info, err := f.Info(); err == nil {
			n += info.Size()
		}
	}
	return n
}

// listedImage is a row of pdfimages -list, and once written out, its files, size and hash.
type listedImage struct {
	page, num        int
	kind             string // image, smask, mask or stencil
	w, h, xppi, yppi float64
	obj              string  // the PDF object, or "[inline]" and the row for an inline image
	est              float64 // the most bytes its file should take
	maskNum          int     // the row of its smask or mask, or -1

	written        bool
	path, maskPath string
	size           int64    // of its file
	sum            [32]byte // of its file, and of its mask's
}

// listedImages parses pdfimages -list output:
//
//	page num type width height color comp bpc enc interp object ID x-ppi y-ppi size ratio
//
// where an inline image has "[inline]" for the two fields of its object ID, and an image's
// smask or mask is the row after it. A row it cannot read fails it, since every file
// pdfimages writes must be estimated.
func listedImages(list []byte) ([]listedImage, error) {
	var rows []listedImage
	for _, l := range strings.Split(string(list), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 || f[0] == "page" || strings.Trim(f[0], "-") == "" {
			continue // the header
		}
		n := len(f)
		bad := fmt.Errorf("pdfimages -list printed a line it cannot read: %q", l)
		if n != 15 && n != 16 {
			return nil, bad
		}
		r := listedImage{kind: f[2], obj: strings.Join(f[10:n-4], " "), maskNum: -1}
		var errs [5]error
		r.page, errs[0] = strconv.Atoi(f[0])
		r.num, errs[1] = strconv.Atoi(f[1])
		r.w, errs[2] = strconv.ParseFloat(f[3], 64)
		r.h, errs[3] = strconv.ParseFloat(f[4], 64)
		var bpc int
		bpc, errs[4] = strconv.Atoi(f[7])
		listed, ok := listedSize(f[n-2])
		if errors.Join(errs[:]...) != nil || !ok {
			return nil, bad
		}
		if r.obj == "[inline]" {
			r.obj += f[1]
		}
		r.xppi, _ = strconv.ParseFloat(f[n-4], 64) // 0, not drawn at a size, when unreadable
		r.yppi, _ = strconv.ParseFloat(f[n-3], 64)
		// -j writes a JPEG's stream as it is listed (poppler 26 does for any; an older one may
		// write a CMYK or inline one as PNG, which the kill at the bound catches). -png writes
		// at most 3 samples a pixel, 2 bytes each past 8 bits, plus PNG's framing and deflate's
		// worst case. A stream may still decode to more than it lists, which the kill catches.
		if r.est = listed; f[8] != "jpeg" {
			raw := r.w * r.h * 3 * float64(1+min(1, (bpc-1)/8))
			r.est = max(raw+raw/64+r.h+4096, listed)
		}
		if k := len(rows) - 1; k >= 0 && (r.kind == "smask" || r.kind == "mask") && rows[k].kind == "image" && rows[k].page == r.page {
			rows[k].maskNum = r.num
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// listedSize reads pdfimages' rounded size ("27B", "10.5K", "1.2M"), rounding it up.
func listedSize(s string) (float64, bool) {
	unit := map[byte]float64{'B': 1, 'K': 1 << 10, 'M': 1 << 20, 'G': 1 << 30}[s[len(s)-1]]
	v, err := strconv.ParseFloat(s[:len(s)-1], 64)
	return (v + 0.1) * unit, err == nil && unit > 0
}

// hash reads p's files without holding them, which may be past every cap.
func (p *listedImage) hash() error {
	var err error
	if p.size, p.sum, err = hashFile(p.path); err != nil || p.maskPath == "" {
		return err
	}
	_, mask, err := hashFile(p.maskPath)
	p.sum = sha256.Sum256(append(p.sum[:], mask[:]...))
	return err
}

func hashFile(path string) (int64, [32]byte, error) {
	var sum [32]byte
	f, err := os.Open(path)
	if err != nil {
		return 0, sum, fmt.Errorf("reading an extracted image: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, sum, fmt.Errorf("reading an extracted image: %w", err)
	}
	h.Sum(sum[:0])
	return n, sum, nil
}

// bytes is p's Image: its file, or with a mask an RGBA PNG of the two, the mask's gray
// (as pdfimages writes either kind: 0 transparent, 255 opaque) for alpha, stretched to the
// image's size. An image too large to composite, or that Go cannot decode, is its file alone.
func (p *listedImage) bytes() ([]byte, error) {
	data, err := os.ReadFile(p.path)
	if err != nil || p.maskPath == "" {
		return data, err
	}
	maskData, err := os.ReadFile(p.maskPath)
	if err != nil {
		return nil, fmt.Errorf("reading an extracted image: %w", err)
	}
	for _, b := range [][]byte{data, maskData} {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(b)); err != nil || cfg.Width*cfg.Height > maxMaskedPixels {
			return data, nil
		}
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, nil
	}
	mask, _, err := image.Decode(bytes.NewReader(maskData))
	if err != nil {
		return data, nil
	}
	b, mb := img.Bounds(), mask.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := range b.Dy() {
		my := mb.Min.Y + y*mb.Dy()/b.Dy()
		for x := range b.Dx() {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			c.A = color.GrayModel.Convert(mask.At(mb.Min.X+x*mb.Dx()/b.Dx(), my)).(color.Gray).Y
			out.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, fmt.Errorf("encoding a masked image: %w", err)
	}
	return buf.Bytes(), nil
}

// pageSize is a page's size in pdfinfo's output: page number, width and height in points.
var pageSize = regexp.MustCompile(`(?m)^Page\s+(\d+) size:\s+([\d.]+) x ([\d.]+) pts`)
