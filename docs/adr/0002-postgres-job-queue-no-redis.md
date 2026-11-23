# Background jobs run on a Postgres queue, not Redis/Celery

Document indexing, audio transcription and re-indexing run as background jobs in a Postgres-backed queue (River for Go). The API and the worker live in one Go binary. Dify uses Celery and Redis for this; we leave Redis out so that the infrastructure is only Go, Postgres and Qdrant, and a job can be enqueued in the same transaction that creates its Document. Our job volume (a few documents at a time, not thousands of jobs a second) is well within what a Postgres queue can handle.
