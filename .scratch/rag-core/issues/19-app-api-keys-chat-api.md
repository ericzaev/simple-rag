# 19: App API Keys and public Chat API

**What to build:** An integrator with an App-scoped API Key chats on behalf of End Users over SSE, passes optional Metadata filters, manages End Users' Conversations and Feedback, transcribes audio, and shows answer Images through signed URLs.

**Blocked by:** 18, 06, 09, 15

**Status:** ready-for-agent

- [ ] Admin can create and revoke API Keys scoped to one App
- [ ] Sending a message requires an End User identifier and accepts an optional Conversation id and optional Metadata filters (ANDed into the effective filter); the response is SSE with the same events as the UI
- [ ] Conversations are isolated per (App, End User): listing and continuing works only within one End User
- [ ] Feedback can be submitted for a Message; a transcribe endpoint uses the App's speech-to-text Model
- [ ] Image markers in answers and citations become signed URLs that expire after 1 hour (HMAC key derived from the master key with HKDF), plus `image_id`; a valid signature serves the image, and an expired or tampered one gets 403
- [ ] Unpublished Apps can still be called with their API Key (publishing only affects Members)
