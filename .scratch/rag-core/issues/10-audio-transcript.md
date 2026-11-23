# 10: Audio Documents and Transcript

**What to build:** An Admin uploads an audio file (mp3, wav, m4a, ogg, webm). A speech-to-text Model turns it into a Transcript, which is indexed like text.

**Blocked by:** 07

**Status:** done

- [x] The Knowledge Base, or the upload, uses a configured speech-to-text Model for audio
- [x] Audio is transcribed in a background job with its own long timeout (minutes, not River's 1-minute default); Document Status reflects progress
- [x] Audio over the speech-to-text Model's max file size (25 MB by default) fails with a clear reason; audio is never split
- [x] The Transcript becomes the Document's text and is chunked and embedded as usual
- [x] Tested against the fake server's transcription endpoint

## Comments

**Built.**
- `knowledge_bases.speech_to_text_model_id`: nullable, FK RESTRICT, with a `ListModelUsages` arm. The rename guard now applies only to embedding Models.
- Settings has an "Аудио" card with the picker. PUT replaces the settings, so the form always sends the value.
- Audio uploads: .mp3, .wav, .m4a, .ogg, .webm.
  - 422 `speech_to_text_model_required` when the Knowledge Base has no Model.
  - 413 `audio_too_large` (`provider.FileTooLargeError`) over the Model's `max_file_size_bytes`. Audio is never split.
  - The Model row is read without decrypting the provider key, and a nil limit means no limit.
- Transcription runs in a separate River job, `transcribe_document`, with `TRANSCRIBE_TIMEOUT` (default 30m, at most `jobs.MaxTranscribeTimeout` = River's explicit 1h rescue − 10m).
  - New Document Status `transcribing`: queued → transcribing → queued → indexing → ready / failed.
  - The guard `status IN ('queued','transcribing') AND text = ''` makes reruns and rescues no-ops.
  - The Transcript goes through `extract.NormalizeText` and is stored as `documents.text`; `index_document` is enqueued in the same transaction.
  - Failure reasons are transcription-specific (timeout, provider refusal, empty Transcript, Model removed). The sweep (`FailInterruptedWork`, kind string kept) picks its reason by status.
- Upstream, the provider gets the file as `audio.<ext>` with an audio MIME type, and the call is cancelled through ctx.
- The UI:
  - statuses "Расшифровывается" (info, polled) and "Транскрипт" on the Document page;
  - per-file outcomes naming the Model's limit;
  - the original stays downloadable.
- Docs: GLOSSARY, spec.md, the uiux skill (term + colour) and the nuxt skill (polling) are updated for `transcribing`.
- Also fixed (a flake found here): the Qdrant client sent POSTs on stale keep-alive connections, giving an EOF and a 500.
  - Requests are now marked replayable (an empty `Idempotency-Key`), and the idle timeout is 3s.
  - A replayed collection create that gets 409 counts as success.

**Tests.**
- `knowledge/audio_test.go`:
  - Model required, set and cleared, plus in-use delete;
  - all five extensions transcribed → ready, with normalized Chunks and a byte-identical original;
  - a 413 that is never sent;
  - provider refusal;
  - a stalled transcription killed by the 2s timeout, with the upstream request cancelled;
  - a rerun after success and in the queued window does nothing;
  - an interrupted transcription.
- `provider`: size refusal, filename and content type.
- `cmd/server`: timeout bounds.
- `vector/vector_test.go`: a stale-connection replay and a 409-as-success create.
- The UI was checked in headless Chrome against throwaway containers.

**Deviations.**
- The speech-to-text Model lives on the Knowledge Base, not on each upload.
- The whole upload is written to disk before the audio size check (`ponytail:`), so the client always gets a clean 413.
- The Document API has no `text` field, so the Transcript shows through its Chunks.
- The job reads the Knowledge Base's current Model at run time, so queued audio uses a changed Model, and fails if the Model was cleared. The UI hint says so.
- Raw text stays Disarm-only. Only Transcripts are normalized.

**Nits to pick up later.**
- River retry backoff for provider 5xx and 429 is untested.
- PUT clears `speech_to_text_model_id` when it is omitted (whole-object replace semantics).
- The audio extension list exists in Go (`provider.IsAudio`) and in TS (`files.ts`).
- The 413 `audio_too_large` message is English; the UI rebuilds it from the models list.
- The Qdrant idle timeout of 3s assumes actix's 5s default, which wasn't confirmed in Qdrant's docs.
