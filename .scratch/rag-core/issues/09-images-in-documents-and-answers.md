# 09: Images in Documents and answers

**What to build:** Images inside DOCX files (both DrawingML and legacy VML) and base64 images in md and html are extracted, kept as markers at their original position in the text, and can appear inside chat answers when relevant (ADR 0007). Asking about road sign 1.13 from `pdd-signs.docx` shows the sign.

**Blocked by:** 07, 05

**Status:** done

- [x] Extract returns Image blobs plus `![](image:<id>)` markers at their original positions; `pdd-signs.docx` yields all images from both a:blip (DrawingML) and v:imagedata (VML) references
- [x] Images are stored next to the Document's original on the files volume, with metadata (mime, size, sha256, dimensions) in Postgres; unchanged images are not rewritten on re-index
- [x] The chunker never splits a marker; markers are removed from the text that gets embedded but kept in Chunk text
- [x] Images are served only after an access check (session)
- [x] The chat context includes markers and the prompt tells the model to copy a relevant marker; markers in the answer that don't belong to retrieved Chunks are removed
- [x] The UI renders markers as images inside answers and shows Image thumbnails in citations
- [x] Deleting a Document deletes its Images

## Comments

- From 04: the splitter in the `chunk` module has no Image-marker protection yet; it belongs to this ticket.

**Built (09).**
- Extract returns Images plus `![](image:<uuid>)` markers at their original positions.
  - Sources:
    - docx DrawingML `a:blip` and VML `v:imagedata`, skipping `mc:Fallback`, `w:del` and `w:moveFrom`;
    - base64 `data:` images in md (including wrapped lines) and html.
  - The id is `uuid.NewSHA1(uuid.Nil, sha256(bytes))`, so markers are stable across re-index.
  - Kept types: png, jpeg, gif, webp, bmp. EMF, WMF, TIFF and SVG are dropped.
  - Marker-shaped text that came from the source file or raw text is disarmed (`![](image :…)`).
  - Normalization leaves markers alone; the homoglyph fix used to break 67 of the 383 ids.
- `pdd-signs.docx` has 383 distinct images: 349 `w:drawing` with 383 `a:blip`, plus 49 VML refs that duplicate `mc:Choice` blips. This differs from the spec's "349 + 49".
- Storage:
  - files: `kb/<kb>/docs/<doc>/images/<id>`;
  - table: `images` (mime, size, sha256, width, height), PK `(id, document_id)`, cascading from `documents`.
  - Unchanged images are not rewritten on re-index, and gone ones are removed.
  - A permanent indexing failure, the interrupted sweep, and a Knowledge Base deleted mid-indexing all remove image rows and files.
- Chunker:
  - never splits a marker;
  - markers cost 0 against chunk_size;
  - a marker-only window is joined to a neighbouring Chunk;
  - with overlap 0, a marker lands in exactly one Chunk;
  - `EmbedText` strips markers before embedding.
- `GET /api/images/{id}`:
  - Access: any session. An Admin sees every Image; a Member sees Images of Knowledge Bases attached to Published Apps, via `apps.VisibleKnowledgeBaseIDs`.
  - Only Images of `ready` Documents are served.
  - Headers: `nosniff`, `CSP: sandbox`, ETag, `private, no-cache`, and Range support.
- Chat:
  - The context carries markers, and the prompt tells the model to copy a relevant one.
  - Answer markers are filtered against the retrieved Chunks' real Images (from `ListReadyChunks`), and alt text is canonicalized.
  - Deltas hold back possible marker text until it completes. Only text actually sent is saved.
  - `RetrievedChunk.image_ids` lists the Chunk's Images.
- UI:
  - markers render as images inside answers, while streaming too, in Preview, chat, resumed Conversations and Logs;
  - 48px citation thumbnails, capped at 6 plus "+N";
  - Chunk previews show an image icon, and the Document page's Chunks show 56px images;
  - fixed-size boxes, lazy loading, alt text, and an error placeholder with one retry.

**Tests.**
- `extract/images_test.go`:
  - pdd-signs counts and 1.13 placement;
  - DrawingML, VML and tracked deletions;
  - base64 md and html, including wrapped lines;
  - homoglyph-safe markers;
  - disarming typed markers;
  - unpack limit.
- `chunk_test.go`: markers are never cut, each lands in exactly one Chunk, and `EmbedText` leaves them out.
- `knowledge/images_test.go`:
  - storing and serving;
  - re-index without rewriting files;
  - a permanent failure drops images;
  - Knowledge Base deleted mid-indexing;
  - cascades.
- `chat/images_test.go`:
  - the 1.13 worked example with invented markers dropped;
  - a typed marker from another Knowledge Base;
  - held-back text not saved on failure;
  - Member access.
- The UI was checked in headless Chrome against throwaway containers with pdd-signs.docx.

**Deviations.**
- The images PK is `(id, document_id)`, so the same image in two Documents gets one row and file each. The postgres skill notes the exception.
- Width and height are NULL for webp and bmp.
- Images return 404 while their Document re-indexes, matching the Chunk lookup.
- Document deletion is exposed in ticket 16. Rows cascade already, but 16's delete must remove `documentDir(kb, doc)`.
- Signed `/v1/images` URLs are ticket 19.
- Images render inline at the marker rather than as a block figure.

**Nits to pick up later.**
- `GetImage` tries only one copy when a file is missing on the volume.
- A re-index that drops every image leaves an empty `images/` dir.
- The marker grammar is defined in Go (extract, chat) and TS.
- `EmbedText` collapses whitespace only for Chunks with markers.
- The interrupted-sweep image cleanup and the `FailInterruptedIndexing` error join have no tests.
- No EXPLAIN on the changed `ListReadyChunks` (it uses `images_document_id_idx`).
- The image retry wasn't re-checked in a browser.
