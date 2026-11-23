# 05: App and Preview chat

**What to build:** An Admin creates an App (system prompt, chat Model, temperature, max tokens, top_k, attached Knowledge Bases) and asks it questions in the Preview. The answer streams in over SSE, cites the Chunks it used, and the Preview shows the retrieved Chunks with their scores. This is the first end-to-end RAG path.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] Admin can create and edit an App with system prompt, chat Model, temperature, max tokens, history window, top_k and attached Knowledge Bases
- [ ] Preview: the question is embedded, the Knowledge Base is searched with its threshold, and the chat Model answers from context with [n] citations
- [ ] The answer streams as SSE message deltas and ends with an event carrying the message id, citations (Document title, Chunk text, score) and usage when the Model supports streamed usage
- [ ] The Preview trace shows the retrieved Chunks with scores and timing
- [ ] When nothing passes the threshold, the App's configured "not found" reply is returned and no chat call is made (verified against the fake server)
- [ ] The prompt instructs the model to answer only from context, answer in the question's language, and decline to count or total across documents
- [ ] Closing the stream cancels the upstream chat request; the partial answer is saved and flagged
- [ ] The web client reads SSE with fetch and ReadableStream (POST plus cookie), not EventSource

## Comments

**Hand-off from 03 (in-use deletion of Models).**
- Reference the chat Model with `apps.chat_model_id … REFERENCES models (id) ON DELETE RESTRICT`. Do the same later for the Classification and speech-to-text model columns.
- Add an `UNION ALL` arm with kind `app` to `ListModelUsages` in `server/queries/provider.sql`.
- Add a test like the one in 04, with `kind:"app"`.
- Temperature and max tokens are not yet sent by `provider.StreamChat`; add them here.
- From 04:
  - Postgres Chunks are written before Qdrant, so a `failed` Document can still have Chunks. Retrieval must keep only Chunks whose Document is `ready`.
  - Use `provider.Service.Resolve(ctx, modelID)` to get a `Target`.
  - The models picker is `GET /api/models?type=`.
- From 04 review: a failed Document may leave Qdrant points behind after its Chunks are deleted. Retrieval must drop any point whose chunk id has no Chunk row of a `ready` Document (spec: "returned chunk ids are checked against Postgres").
