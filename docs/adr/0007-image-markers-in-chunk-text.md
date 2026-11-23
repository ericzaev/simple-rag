# Images live as markers inside Chunk text, and the LLM places them

Images extracted from a Document are stored as files, and the extracted text gets an inline marker such as `![](image:42)` at the position where the Image appeared. The marker stays in the Chunk text and in the LLM context, but is removed before the text is embedded. The prompt tells the chat Model to copy a marker into its answer when that Image is relevant, and the UI and API turn markers into images that Go serves after an auth check. We chose this over pairing each Image with its "nearest caption", which turned out to be unreliable in real DOCX files (the image comes before the caption in some places and after it in others), and over showing every Image of every cited Chunk, which is noisy. v1 extracts Images from DOCX (both DrawingML and VML) and from base64 images embedded in md/html. Images in PDFs and vision-model captions are deferred.

## Consequences

- The LLM can invent a marker that does not exist. Markers in an answer are checked against the Images of the retrieved Chunks, and unknown ones are removed.
- The chunker must never split a marker in two.
- Image files are stored on the files volume next to the Document's original (`kb/<kbId>/docs/<docId>/images/`), and Postgres holds only their metadata. Deleting the Document deletes its Images.
- In API responses, markers are rewritten into signed URLs that expire after 1 hour (`/v1/images/<id>?exp=…&sig=…`), so external frontends can put them straight into `<img>` without exposing their API Key. The signing key is derived from `MASTER_KEY` with HKDF. `image_id` is also returned for clients that prefer to proxy. The built-in UI uses the session cookie instead.
