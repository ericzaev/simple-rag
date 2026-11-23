# 11: Voice input in chat

**What to build:** A User records a question with the microphone in Chrome or Safari. It is transcribed and answered through the normal pipeline.

**Blocked by:** 10, 06

**Status:** ready-for-agent

- [ ] Admin can enable voice input on an App and pick its speech-to-text Model
- [ ] The chat UI records with MediaRecorder; the server accepts webm/opus (Chrome) and mp4 (Safari)
- [ ] The transcribed text is shown as the question and goes through the same pipeline as typed text
- [ ] Errors (too long, transcription failure) are shown to the User without breaking the Conversation
