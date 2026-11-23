# 10: Audio Documents and Transcript

**What to build:** An Admin uploads an audio file (mp3, wav, m4a, ogg, webm). A speech-to-text Model turns it into a Transcript, which is indexed like text.

**Blocked by:** 07

**Status:** ready-for-agent

- [ ] The Knowledge Base, or the upload, uses a configured speech-to-text Model for audio
- [ ] Audio is transcribed in a background job with its own long timeout (minutes, not River's 1-minute default); Document Status reflects progress
- [ ] Audio over the speech-to-text Model's max file size (25 MB by default) fails with a clear reason; audio is never split
- [ ] The Transcript becomes the Document's text and is chunked and embedded as usual
- [ ] Tested against the fake server's transcription endpoint
