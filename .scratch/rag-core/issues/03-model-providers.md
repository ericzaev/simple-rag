# 03: Model Providers and Models

**What to build:** An Admin connects OpenAI-compatible endpoints and registers the Models available through them, so that later features can pick a chat, embedding or speech-to-text Model. Provider API keys are protected.

**Blocked by:** 01

**Status:** ready-for-agent

- [ ] Admin can create, edit and delete a Model Provider (name, base URL, API key); several providers can coexist
- [ ] API keys are stored encrypted with AES-GCM under the master key from env, and every API response and screen shows them only masked
- [ ] "Test connection" calls the provider and reports success or the error
- [ ] Admin can register Models under a provider with exactly one type (chat, embedding, speech-to-text) and capability flags: structured output, streamed usage, max input tokens, and max file size for speech-to-text
- [ ] Deleting a Model or Provider that is in use is refused with a list of what uses it
- [ ] A CLI command re-encrypts all provider keys from an old master key to a new one
- [ ] The provider client supports streaming chat, structured or JSON chat, embeddings and transcription against the fake server, and cancels upstream when the request context is cancelled
