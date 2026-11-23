# 08: PDF extraction via pdftotext

**What to build:** PDF files can be uploaded and indexed with good text quality by using poppler's pdftotext (ADR 0006). Scanned PDFs fail clearly.

**Blocked by:** 07

**Status:** done

- [x] The runtime image is debian-slim with poppler-utils
- [x] PDF text is extracted by pdftotext with a timeout; a hung or malicious PDF fails the Document with a reason and does not block the worker
- [x] A PDF with no text layer fails with a reason saying OCR is not supported
- [x] Repeated headers and footers across pages are removed (fixture test)
- [x] Extract fixture tests cover a normal text PDF, a scanned PDF and a PDF with repeated headers

## Comments

**Built.**
- `.pdf` uploads are extracted by `pdftotext -q -enc UTF-8 - -`. The bytes go in on stdin, so there's no temp file. Default reading order, not `-layout`.
- `extract.Extract(ctx, name, data, Limits)`.
- pdftotext limits:
  - a timeout from `PDFTOTEXT_TIMEOUT` (default 2m; startup refuses ≥ `jobs.IndexDocumentTimeout`);
  - `WaitDelay` 1s;
  - output capped while it streams by `MAX_EXTRACTED_TEXT_BYTES` (default 64 MiB), which now caps the extracted text of every format;
  - on Linux, memory capped by `ulimit -S -v` from `PDFTOTEXT_MAX_MEMORY_BYTES` (default 1 GiB, minimum 64 MiB).
- Failure reasons are permanent and readable, one each for:
  - timeout;
  - output cap;
  - a crash by signal (too complex for the memory limit);
  - the memory limit can't be set;
  - broken or password-protected PDF (exit 1);
  - copying not permitted (exit 3);
  - pdftotext not installed (there's also a startup warning).
  A cancel of the job's own ctx stays retryable (snooze).
- A PDF with no text layer (empty after NFKC and stripping invisible characters) fails with "OCR is not supported".
- Header/footer removal is shared by every format. An edge line repeated on at least half of the pages, and at least 3, is dropped if:
  - it repeats exactly, or
  - it differs only by a number that tracks the page index with a fixed offset ("Страница N из M", "- N -", bare page numbers).
  Empty trailing pages, such as pdftotext's final `\f`, don't count.
- Runtime image: debian trixie-slim with poppler 25.03, checked with a full `docker build`.
- `web/package-lock.json` was re-synced: two missing optional `@emnapi/*` entries were added. Before, `npm ci`, and therefore `docker build`, failed.
- The UI picker accepts `.pdf`, and the format hint lists pdf.

**Tests.**
- `internal/extract`, on fixtures `rules.pdf`, `scan.pdf` and `regulation.pdf`, plus `testkit.PDF`-generated PDFs:
  - text PDF;
  - scan → OCR reason;
  - header and footer removal;
  - page counters dropped while numbered headings are kept;
  - a header on exactly half the pages;
  - a hung pdftotext killed on timeout and on cancel;
  - output cap;
  - the memory limit and a crash reason;
  - pdftotext missing;
  - a broken PDF.
- `internal/knowledge`: a PDF reaches `ready` with no headers and downloads byte-identical; a scan fails with the OCR reason; a hung pdftotext fails the Document and the worker goes on.
- `cmd/server`: config validation for the timeout and the memory minimum.
- The helpers `NeedPdftotext`, `FakePdftotext` and `PDF` are in `internal/testkit/pdf.go`.

**Deviations.**
- New config: `PDFTOTEXT_TIMEOUT`, `PDFTOTEXT_MAX_MEMORY_BYTES`, `MAX_EXTRACTED_TEXT_BYTES`. `MAX_UNZIPPED_BYTES` is the docx unpack limit only.
- The memory limit applies on Linux only. macOS doesn't enforce `ulimit -v`.
- Known limitation (`ponytail:`): headings that count up exactly with the page are dropped as a page counter, for example one article per page with "Статья 1." on page 1, "Статья 2." on page 2. pdftotext's plain-text output has no font or position data to tell them apart.
- A PDF whose only text is removed headers/footers fails with the generic "nothing to index".

**Nits to pick up later.**
- NFKC can expand text past `MAX_EXTRACTED_TEXT_BYTES` after the check.
- A zero-value `extract.Limits{}` (as passed in `jobs_test.go`) fails every extraction. There are no defaults or validation in `knowledge.New`.
- The exit-125 reason ("memory limit can't be set") was checked by hand only.
- Password-protected PDFs aren't supported.
- `in-progress` is not in the triage label list.
