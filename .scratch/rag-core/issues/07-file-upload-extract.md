# 07: File upload and text extraction

**What to build:** An Admin uploads txt, md, html, csv and docx files to a Knowledge Base. Their text is extracted, normalized and indexed. The original can be downloaded. Uploading the same file twice is refused. Extraction is its own seam: file bytes in, normalized text out, tested on real fixture files.

**Blocked by:** 04

**Status:** done

- [x] Upload accepts txt, md, html, csv and docx; the original is stored on the files volume and can be downloaded by Admins (served with ServeContent after an access check)
- [x] Extract is a pure function tested on fixtures: docx text (including `pdd-signs.docx`), html, md, csv
- [x] Normalization: NFKC; Latin look-alike letters inside Cyrillic words become Cyrillic (all 136 `ĸ` in `pdd-signs.docx` become `к`); repeated header and footer lines are removed
- [x] A docx that decompresses past the configured limit (zip bomb) fails with a clear reason
- [x] Files over the upload limit (50 MB by default) are rejected with 413; Go enforces the body limit itself
- [x] Uploading a file whose bytes hash matches an existing Document without External ID in the same Knowledge Base is refused with 409 and the existing id; the UI shows "already uploaded" with a link; a unique index stops concurrent double uploads
- [x] The upload form lets the Admin select several files at once

## Comments

- From 04: `documents.content_hash` (hex sha256 of the raw text) is stored, but there is no unique index yet. The dedupe partial unique index `(kb_id, content_hash) WHERE external_id IS NULL` belongs to this ticket.

**Built (07).**
- Upload: `POST /api/knowledge-bases/{id}/documents/upload` takes one multipart `file` part per request.
  - Accepted types: txt, md, html/htm, csv, docx.
  - The file streams to `FILES_PATH/kb/<kb>/docs/<doc>/original`, hashed (sha256) as it is written.
  - The Document row and its `index_document` job are created in one transaction.
  - The job reads the original, extracts the text, stores it in `documents.text`, then chunks and embeds as before.
- Download: `GET /api/documents/{id}/file`, admin-only, served with `http.ServeContent` and headers `attachment`, `nosniff` and `CSP: sandbox`. A raw-text Document or a missing file gives 404.
- Extract (`server/internal/extract`) is a pure function, `[]byte → text`, covering:
  - docx body text; header and footer parts are never read, tables are joined with ` | `, and deleted text and field codes are skipped;
  - html, md, and csv rows as `header: value`;
  - UTF-16 with a BOM, and a Windows-1251 fallback; NUL text fails with a clear reason.
- Normalization:
  - NFKC, then soft hyphens and zero-width characters are removed;
  - look-alike Latin letters inside Cyrillic words become Cyrillic, plus lone lowercase a/o/c/y/k/ĸ (the one-letter Russian words);
  - lone capitals are never converted, so "категории B" stays;
  - repeated header and footer lines are dropped across `\f` pages.
- Zip bomb: the unzipped size is capped at `MAX_UNZIPPED_BYTES` (default 256 MiB). The Document fails with a "may be a zip bomb" reason.
- Upload limit: `MAX_UPLOAD_BYTES` (default 50 MiB) gives 413. The body is capped in Go before multipart parsing.
- Dedupe: the hash covers file bytes for uploads and the raw text for text Documents. Two indexes back it:
  - partial unique `(kb_id, content_hash) WHERE external_id IS NULL AND status <> 'failed'`, which answers 409 `duplicate` with `existing_id`;
  - the companion `(kb_id, external_id) WHERE external_id IS NOT NULL`.
- UI:
  - "Загрузить файлы" opens a multi-file picker and sends one request per file.
  - An inline "Загрузка файлов" card shows each file's outcome: queued, duplicate with "Открыть документ", too large, unsupported, empty, or error.
  - Unexpected errors go to the shared toast with the request id.
  - The Document page has an "Оригинал" download link and the size.
  - The "add text" form shows the 409 duplicate link.

**Tests.**
- `internal/extract`:
  - each format;
  - `pdd-signs.docx`: all 136 ĸ→к and no mixed-script words;
  - homoglyph edge cases;
  - headers and footers;
  - zip bomb;
  - UTF-16 and NUL;
  - HTML inline tags.
- `internal/knowledge/upload_test.go`:
  - every format indexed and downloaded byte-identical, plus a Range request;
  - the limit: exactly at it gives 202, one byte over gives 413;
  - unsupported and empty files;
  - 409 duplicates, including 8 concurrent uploads giving one 202;
  - re-upload after a failure;
  - zip bomb through HTTP.
- `internal/httpapi/errors_test.go`: an interrupted upload is a 400 with no log; another EOF is a logged 500.
- The UI was checked in headless Chrome against throwaway containers.

**Deviations.**
- One file per request. The UI sends several in sequence.
- Migration 00007 deletes pre-existing identical non-failed raw-text Documents (oldest kept), so the unique index can be built. Their vectors stay until retrieval filtering or the 16 reconcile. The Down migration cannot restore them.
- Raw-text Documents are deduplicated too, and raw text equal to an uploaded file's bytes is a 409.
- A failed Document doesn't count toward dedupe. The postgres skill's index rule is updated to match.
- `documents.external_id` was added (nullable, not exposed yet; ticket 18).
- Additions:
  - the Windows-1251 fallback;
  - `.htm`;
  - csv delimiter detection.
- For uploads, kin-openapi body validation is skipped (`x-upload-body`), so multipart streams straight to the handler.
- Deleting a Knowledge Base also removes `kb/<id>/` from the files volume (untested).
- New config: `FILES_PATH`, `MAX_UPLOAD_BYTES`, `MAX_UNZIPPED_BYTES`. compose adds a `files` volume.
- Title is the full filename. The DocumentDetail mockup shows it without the extension.
- No byte-level progress bar (fetch can't report it) and no drag-and-drop.

**Nits to pick up later.**
- The upload limit is not exposed. The 413 body names it only in English.
- The generated type for the binary `file` field is `string`, which needs a FormData cast.
- Header/footer removal only splits pages on `\f`, which no 07 format produces. It matters for PDF in 08.
- Extract reads the whole original into memory, up to the upload limit.
- If a failed Document is ever re-indexed while a live copy exists, it would hit the unique index.
- Docx: a `w:tab` inside `w:tabs` (tab stops) also emits a tab.
- A filename with invalid UTF-8 or NUL gives 500 instead of 422.
- Deleting a Knowledge Base during an upload can leave empty directories.
- Startup names a random one of two invalid size settings (it ranges over a map).
- A missing original's 404 has no test.
- `DropVectors` now also removes files, but its name doesn't say so.
- The duplicate-409 link label moved to `documents.openExisting`.
