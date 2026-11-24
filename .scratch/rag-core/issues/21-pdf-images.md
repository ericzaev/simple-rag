# 21: Images from PDFs

**What to build:** Images inside PDF files are extracted and kept as markers in the Document's text, as DOCX Images already are (ADR 0007), so chat answers can show them. Only extract changes: storage, the chunker, chat, signed URLs and the UI already handle any `![](image:<id>)` marker.

**Blocked by:** 08, 09 (both done)

**Status:** done

- [x] A PDF's raster images come out of `extract.Extract` as Images, with `![](image:<id>)` markers in the text, using the same id scheme (`uuid.NewSHA1(uuid.Nil, sha256(bytes))`) and the same kept types (png, jpeg, gif, webp, bmp)
- [x] Each image's page comes from `pdfimages` (poppler-utils, already in the runtime image), and its marker goes at the end of that page's text (pages are split by `\f`), in the order `pdfimages` lists them. pdftotext's text and the header/footer removal stay as they are
- [x] Soft masks (`smask`) and stencil masks are not emitted as separate Images; an image with a mask comes out as one picture
- [x] Decorative images are skipped: tiny ones (lines, bullets, icons under a size threshold) and ones that repeat on most pages (logos in headers/footers, which the header/footer removal already drops as text)
- [x] Images that cover almost a whole page (scanned pages in a mixed PDF) are skipped. A PDF with no text layer still fails with the "OCR is not supported" reason, rather than becoming a Document made only of page-sized Images
- [x] Image extraction runs with the same protections as pdftotext, reusing `PDFTOTEXT_TIMEOUT` and `PDFTOTEXT_MAX_MEMORY_BYTES`, and with caps of 1000 Images and 256 MiB of image bytes per Document. Past a cap the Document keeps its text and the Images up to the cap; the rest are dropped and a warning is logged with the Document id
- [x] A PDF whose image extraction fails for a reason specific to images (a broken image stream, say) still indexes its text
- [x] Fixture tests: a text PDF with images at known places (the markers land on the right pages, in order), a logo on every page (dropped), an image with an smask (one Image), a scanned PDF (still the OCR error), a hung extractor killed on timeout
- [x] ADR 0007, the spec's Out of scope list ("Images from PDFs") and the README's Features are updated

## Decisions (triage)

- Placement: end of the image's page (`pdfimages`), not exact position (`pdftohtml -xml`). Revisit only if page-level placement mixes up images on dense pages.
- Page-sized images are skipped.
- Over a cap: keep the text, drop the extra Images, log a warning.
- Vector graphics (diagrams drawn as PDF paths) are out of scope.

## Comments

**Built.**
- `extract/pdfimages.go`. After pdftotext, `pdfimages -list` is parsed (trailing columns read from the end, so `[inline]` rows parse), then `pdfimages -j -png` writes the images to a temp dir. Each Image goes through the existing `images.add` (same id scheme and kept types). Its marker goes on its own line at the end of its page's text, once per page. `dropHeadersFooters` never treats a markers-only line as a header or footer.
- Skipped: masks as separate Images, images under 48 px or shown under 36 pt, the same bytes on at least 3 pages and at least half of them (logos), and images over 85% of the page area (page sizes from `pdfinfo`, which is optional: without it the page-sized rule is skipped). A PDF with no text layer still fails with the OCR reason before any image work.
- Masks: an `smask` or `/Mask` row (listed right after its image, same object) is composited into an RGBA PNG (stdlib, nearest-neighbour scaling, up to 25 Mpx).
- Protections: one `PDFTOTEXT_TIMEOUT` deadline shared by pdftotext, pdfimages and pdfinfo; the `ulimit -S -v` wrapper (`poppler()` helper). Caps are 1000 Images and 256 MiB of image bytes, charged only when an Image is kept. What pdfimages writes is bounded at 2 × the byte cap in two ways: an estimate from `-list` picks `-l <last page>` (DCT at its listed size, anything else at its raw PNG size), and a 10 ms dir-size watch kills pdfimages past the bound, with `ulimit -f` added on Linux. After a kill, Images written in full are kept.
- Failures: any image-specific failure (a pdfimages error, a timeout, the bound) keeps the text. `Result.ImagesErr` and `Result.ImagesDropped` (distinct Images) are logged by `knowledge` with `document_id` through an injected `*slog.Logger` (`knowledge.New` gained a logger parameter).
- Docs: ADR 0007 (PDF images, placement, rules, bounds), spec Out of scope, README (Features, extraction, env table, requirements).

**Tests.** In `extract/images_test.go`:
- placement on the right pages in order, with logo, tiny and page-sized images skipped;
- smask and `/Mask` compositing (alpha 0 on the masked half);
- inline image;
- caps, with drops counted once;
- an image drawn twice on a page gets one marker;
- the write bound by estimate, and the kill on a Flate+DCT bomb (peak at most 32 MB over a 2 MB bound);
- JPEG and CMYK JPEGs bounded by their stream size;
- a failing or hung pdfimages, and the shared deadline;
- no pdfinfo;
- a scan still fails with the OCR reason.

`knowledge/images_test.go`: a PDF Image is stored and served at its marker. The tests also passed on Linux with Debian's poppler 25.03. The orchestrator ran the round-2 reviewer's PDFs: the 2.9 KB bomb that used to write 1.9 GB now peaks at 537 MB against the 536.9 MB bound and keeps its text and Image. In the reviewer's run, 1000 RGB photos (201 MB) gave 1000 Images, 0 dropped, in 7.7 s.

**Deviations.**
- Caps are constants in `main.go`, not env vars.
- pdfinfo is a new runtime tool (it ships in poppler-utils).
- In txt/md with `\f`, a markers-only edge line is no longer dropped as a header.
- The write bound is 2 × `MaxPDFImageBytes` (512 MiB). Images on pages past it count as dropped.

**Nits to pick up later.**
- JPEG and mask `/Decode` (and `/Matte`) are ignored: an inverted JPEG comes out as a negative.
- Markers can push the text past `MAX_EXTRACTED_TEXT_BYTES`.
- `pdfText` and `pdfImages` both take `ctx, deadline` (a Data Clump; one ctx with a deadline would do).
- `NeedPdftotext` also requires pdfimages and pdfinfo, which its name doesn't say.
- The log key is `"error"`, while other packages use `"err"`.
- The `Limits` caps literal is repeated in tests.
- `listedImage` mixes a parsed row with extraction state.
- A logo stored as a separate object on pages past the bound counts as dropped (`ponytail:` comment).
- The dir watch overshoot depends on write speed on macOS (Linux has `ulimit -f`).
- `pdfImages` is long.

