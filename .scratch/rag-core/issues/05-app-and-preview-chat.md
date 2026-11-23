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
