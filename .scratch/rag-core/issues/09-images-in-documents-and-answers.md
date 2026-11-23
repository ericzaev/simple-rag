# 09: Images in Documents and answers

**What to build:** Images inside DOCX files (both DrawingML and legacy VML) and base64 images in md and html are extracted, kept as markers at their original position in the text, and can appear inside chat answers when relevant (ADR 0007). Asking about road sign 1.13 from `pdd-signs.docx` shows the sign.

**Blocked by:** 07, 05

**Status:** ready-for-agent

- [ ] Extract returns Image blobs plus `![](image:<id>)` markers at their original positions; `pdd-signs.docx` yields all images from both a:blip (DrawingML) and v:imagedata (VML) references
- [ ] Images are stored next to the Document's original on the files volume, with metadata (mime, size, sha256, dimensions) in Postgres; unchanged images are not rewritten on re-index
- [ ] The chunker never splits a marker; markers are removed from the text that gets embedded but kept in Chunk text
- [ ] Images are served only after an access check (session)
- [ ] The chat context includes markers and the prompt tells the model to copy a relevant marker; markers in the answer that don't belong to retrieved Chunks are removed
- [ ] The UI renders markers as images inside answers and shows Image thumbnails in citations
- [ ] Deleting a Document deletes its Images

## Comments

- From 04: the splitter in the `chunk` module has no Image-marker protection yet; it belongs to this ticket.
