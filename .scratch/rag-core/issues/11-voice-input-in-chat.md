# 11: Voice input in chat

**What to build:** A User records a question with the microphone in Chrome or Safari. It is transcribed and answered through the normal pipeline.

**Blocked by:** 10, 06

**Status:** done

- [x] Admin can enable voice input on an App and pick its speech-to-text Model
- [x] The chat UI records with MediaRecorder; the server accepts webm/opus (Chrome) and mp4 (Safari)
- [x] The transcribed text is shown as the question and goes through the same pipeline as typed text
- [x] Errors (too long, transcription failure) are shown to the User without breaking the Conversation

## Comments

**Built.**
- `apps.speech_to_text_model_id`: nullable, FK RESTRICT, with a `ListModelUsages` arm (kind `app`). Null means voice is off.
- `ChatApp.voice_input` tells Members whether voice is on, without exposing model details.
- The App form has «Голосовой ввод» with a «Модель speech-to-text» picker. It always sends the field and restores the last Model on re-enable.
- `POST /api/apps/{id}/transcripts`: multipart, one `file` part, returns `{text}`. Members and Admins can call it, visibility rules apply, and nothing is stored.
  - Format is detected from the bytes: WebM, MP4/M4A by ftyp brand (rejects heic/avif/mif1/qt), Ogg, WAV, MP3 (excludes ADTS AAC). The upstream request uses `audio.<ext>` and the matching MIME type.
  - The upload is spooled under `<FILES_PATH>/tmp`, always removed, and leftovers are swept at startup.
  - The size check comes before sniffing. Transcription has a 2-minute timeout, and ctx cancellation passes upstream. The body is drained on every outcome.
  - Errors:
    - 404 for an unknown or invisible App;
    - 409 `voice_input_disabled`;
    - 413 `audio_too_large`;
    - 422 `file`: `required`, `unsupported_file_type`, `no_speech`, `question_too_long`;
    - 400 for an interrupted upload;
    - 502 `upstream_error`.
- The client sends the transcribed text through the same `ask` as typed text, to `/messages` or `/preview`, so there is one answer pipeline.
- The composer (`useVoice` + `Composer.vue`), shared by Member chat and Preview:
  - MediaRecorder prefers webm/opus, then mp4;
  - recording strip with `role=timer`, 2:00 auto-stop, cancel, and mic tracks always released;
  - an attempt token prevents stream leaks;
  - Send is blocked while voice is busy, and the mic can always stop a recording;
  - a typed draft is kept;
  - Russian errors in a `UAlert`, with the request id for unexpected ones;
  - a live region announces state changes, and focus is returned afterwards.
- Hardening found in review:
  - provider transport and decode failures are `UpstreamError` (502) in every provider call;
  - Member-facing 502 messages are generic (no provider host/port), with details logged at warn;
  - `knowledge.ErrEmbedding` wraps its cause, so cancelling during question embedding gives 499.

**Tests.**
- `apps_test.go`: voice on, off and type-checked; in-use delete.
- `chat/voice_test.go`:
  - Chrome WebM and Safari MP4 recordings answered like typed questions;
  - Preview on an unpublished App, and a Member gets 404;
  - every error code, leaving the Conversation untouched;
  - over-limit non-audio gives 413;
  - an interrupted upload gives 400;
  - an unreachable provider gives 502 with no host in the body;
  - leftover spool files swept;
  - a disconnect cancels upstream.
- `provider/client_test.go`: AudioName brand and ADTS table; transport and decode errors become UpstreamError.
- The UI was checked in headless Chrome with a fake microphone against throwaway containers.

**Deviations.**
- Pipeline step 1 is a client round-trip (`/transcripts`, then ask) rather than a server-side branch. This matches the spec's App-scope "transcribe audio", and ticket 19 can reuse `chat.Service.Transcribe`.
- Ogg, WAV and MP3 are accepted beyond webm and mp4.
- "Too long" is judged by bytes and transcript length, not duration.
- Preview and logs don't record that speech-to-text ran.
- Side effects: an Admin creating a Knowledge Base with an unreachable embedding provider now gets the generic 502 message.

**Nits to pick up later.**
- Not verified: a real microphone, Safari's `audio/mp4` path, the permission-prompt race in a browser, and the refusal path that puts the transcript in the box.
- The 2-minute timeout and the body drain have no test that proves them (the Go client can't reproduce a browser reset).
- `provider.AudioName` partly repeats `http.DetectContentType`.
- `Composer.vue` depends on `useRoute()` to cancel on navigation.
- The testkit fake still says "Transcription" in names.
