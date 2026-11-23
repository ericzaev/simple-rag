# 03: Model Providers and Models

**What to build:** An Admin connects OpenAI-compatible endpoints and registers the Models available through them, so that later features can pick a chat, embedding or speech-to-text Model. Provider API keys are protected.

**Blocked by:** 01

**Status:** done

- [x] Admin can create, edit and delete a Model Provider (name, base URL, API key); several providers can coexist
- [x] API keys are stored encrypted with AES-GCM under the master key from env, and every API response and screen shows them only masked
- [x] "Test connection" calls the provider and reports success or the error
- [x] Admin can register Models under a provider with exactly one type (chat, embedding, speech-to-text) and capability flags: structured output, streamed usage, max input tokens, and max file size for speech-to-text
- [x] Deleting a Model or Provider that is in use is refused with a list of what uses it
- [x] A CLI command re-encrypts all provider keys from an old master key to a new one
- [x] The provider client supports streaming chat, structured or JSON chat, embeddings and transcription against the fake server, and cancels upstream when the request context is cancelled

## Comments

**Built.**
- Provider CRUD. Keys are sealed with AES-GCM (random nonce, provider id as AAD) under an HKDF-SHA256 sub-key of `MASTER_KEY` and returned only as a mask (`sk-…3f2a`); on update, omitting the key keeps it, `""` clears it, a value replaces it.
- Test-connection calls `GET {base}/models` with a 10 s timeout, for saved and unsaved settings.
- Models have one type; capabilities that don't fit the type are a 422 `not_applicable`, backed by DB CHECKs.
- Deleting a Model or Provider in use returns 409 `in_use` with `used_by`, backed by FK RESTRICT. Usages fill in from tickets 04 and 05 (see their hand-off comments).
- `rag-assistant rotate-master-key` re-encrypts every key in one transaction that locks the table.
- The provider client streams chat with usage, does structured or JSON chat with a JSON-mode fallback, embeds and transcribes. It surfaces mid-stream errors and cut streams (`ErrStreamCut`), and honours ctx cancellation.
- UI: a Providers page with a table, per-row "Проверить", a form that guards the key, Models per provider with a type-dependent form, delete confirms, and alerts.

**Tests.**
- `internal/provider/provider_test.go`: CRUD, key masking and encryption, test-connection cases, Model capability validation, in-use refusal through a planted RESTRICT table, master-key rotation.
- `client_test.go`: streaming, usage gap, JSON fallback, embeddings (including incomplete answers), transcription, mid-stream error, cut stream, cancellation of all four operations.
- The UI was checked in headless Chrome against the real binary, including a provider-switch race made with a delayed response.

**Deviations.**
- Changing `base_url` while a key is stored, without re-sending the key, is a 422 (`api_key required`), so a stored key is never sent to a new host. Accepted by the orchestrator.
- `max_input_tokens` is allowed only on embedding Models.
- The rotation CLI reads env only.
- The fake's `DisableStreamUsage` now answers 400.
- The check button sits in the status column.
- Failed-check alerts sit under the Models table, as in the mockup.

**Nits to pick up later.**
- ChatJSON doesn't fall back when a Model flagged for structured output rejects json_schema.
- The type→capability rule lives in five places.
- `Service.keys` is a mysterious name, and `ErrInUse` says "Model" even when a Provider is being deleted.
- `Usage.Kind` is a bare string.
- A subtest in `client_test.go` is named "transcription".
- ModelForm's duplicate link closes silently when the Model isn't loaded.
