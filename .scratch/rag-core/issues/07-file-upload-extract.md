# 07: File upload and text extraction

**What to build:** An Admin uploads txt, md, html, csv and docx files to a Knowledge Base. Their text is extracted, normalized and indexed. The original can be downloaded. Uploading the same file twice is refused. Extraction is its own seam: file bytes in, normalized text out, tested on real fixture files.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] Upload accepts txt, md, html, csv and docx; the original is stored on the files volume and can be downloaded by Admins (served with ServeContent after an access check)
- [ ] Extract is a pure function tested on fixtures: docx text (including `pdd-signs.docx`), html, md, csv
- [ ] Normalization: NFKC; Latin look-alike letters inside Cyrillic words become Cyrillic (all 136 `ĸ` in `pdd-signs.docx` become `к`); repeated header and footer lines are removed
- [ ] A docx that decompresses past the configured limit (zip bomb) fails with a clear reason
- [ ] Files over the upload limit (50 MB by default) are rejected with 413; Go enforces the body limit itself
- [ ] Uploading a file whose bytes hash matches an existing Document without External ID in the same Knowledge Base is refused with 409 and the existing id; the UI shows "already uploaded" with a link; a unique index stops concurrent double uploads
- [ ] The upload form lets the Admin select several files at once

## Comments

- From 04: `documents.content_hash` (hex sha256 of the raw text) is stored, but there is no unique index yet. The dedupe partial unique index `(kb_id, content_hash) WHERE external_id IS NULL` belongs to this ticket.
