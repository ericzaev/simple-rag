# 08: PDF extraction via pdftotext

**What to build:** PDF files can be uploaded and indexed with good text quality by using poppler's pdftotext (ADR 0006). Scanned PDFs fail clearly.

**Blocked by:** 07

**Status:** ready-for-agent

- [ ] The runtime image is debian-slim with poppler-utils
- [ ] PDF text is extracted by pdftotext with a timeout; a hung or malicious PDF fails the Document with a reason and does not block the worker
- [ ] A PDF with no text layer fails with a reason saying OCR is not supported
- [ ] Repeated headers and footers across pages are removed (fixture test)
- [ ] Extract fixture tests cover a normal text PDF, a scanned PDF and a PDF with repeated headers
