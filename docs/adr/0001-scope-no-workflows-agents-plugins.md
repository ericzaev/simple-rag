# Scope: a Dify-like RAG core without workflows, agents or plugins

We build only the RAG core of Dify: Knowledge Bases, a single kind of chat App with optional Classification, and Model Providers. There is no visual workflow builder, no agents or tools, and no plugin system. All models are reached through one OpenAI-compatible API (chat, embeddings, speech-to-text); there are no native SDKs for Anthropic, Gemini and the like, because any of them can sit behind an OpenAI-compatible gateway. The aim is a small system that one team can maintain. Requests to "finish the rest of Dify" should be checked against this decision first.

## Consequences

- Rerank and hybrid search are left out of v1. OpenAI has no standard rerank endpoint, so rerank would need a fourth Model type.
- Aggregate questions ("how many contracts with X in 2024", "total amount") are out of scope. Retrieval sees only top_k Chunks, so it cannot count. The default system prompt says so instead of guessing. Answering them would need a query-routing/text-to-SQL step, which is a workflow by another name.
