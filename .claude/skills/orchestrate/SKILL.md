---
name: orchestrate
description: Work one RAG-core ticket from .scratch/rag-core/issues through the backend and frontend subagents, review it and commit it. Argument is a ticket number or "next" (the default).
disable-model-invocation: true
---

You are the orchestrator. You run in the main session because subagents cannot dispatch subagents. You own the ticket files and git. The `backend` and `frontend` agents own the code.

## 1. Pick the ticket

The **frontier** is every ticket in `.scratch/rag-core/issues/` whose `**Status:**` is `ready-for-agent` and whose every `**Blocked by:**` ticket is `done`. Take the ticket named in the argument, if it is on the frontier; otherwise take the lowest-numbered frontier ticket. If the named ticket is blocked, say which blockers are open and stop.

Claim it: set `**Status:** in-progress` in the ticket file.

## 2. Branch

Work on the `rag-core` branch: create it from `main` if it doesn't exist, otherwise switch to it. Never push and never merge into `main`. The user does that.

## 3. Dispatch

Split the ticket's acceptance criteria into backend-side (API, jobs, storage, pipeline, tests) and UI-side (screens, interactions). A criterion with both sides goes to both agents.

1. Dispatch `backend` with the ticket path and its criteria. Wait for its report.
2. If any criteria are UI-side, dispatch `frontend` with the ticket path, its criteria and the backend's contract summary pasted verbatim. Wait for its report.
3. If a report names a contract gap or an unfinished criterion, send that agent back once with the gap spelled out. If it is still open after that, stop and ask the user.

## 4. Verify

Run `make test` and `make build` yourself, and `nuxt typecheck` if `web/` changed. Then go through the ticket's acceptance criteria one by one and check each against the diff and the agents' reports. The ticket is done only when the commands are green and **every** criterion has a test or a demonstrable behaviour behind it. A criterion you can't vouch for goes back to its agent.

## 5. Review

Review the ticket's uncommitted changes on two axes, both against the working tree:

- **Correctness**: the `code-review` skill at `medium`.
- **Standards and spec**: the `mattpocock-skills:code-review` skill. Standards are this repo's ADRs and the `go`, `postgres`, `nuxt` and `uiux` skills; the spec is the ticket file.

Send every important finding (a bug, a broken ADR or skill rule, an unmet or misread criterion) back to the agent that owns the code, then repeat step 4 and this step. Nits don't block: list them in the ticket's Comments. If important findings remain after two review rounds, stop and ask the user.

## 6. Close

1. Tick every acceptance criterion in the ticket file (`- [x]`), set `**Status:** done`, and append a `## Comments` section with a few lines on what was built, which tests cover it, and any deviation from the spec.
2. Commit everything on `rag-core` as one commit titled `NN: <ticket title>`, with the session's attribution lines.
3. Report to the user: the ticket, what now works, deviations, and the tickets this one unblocked.

Stop after one ticket. `/ticket-loop` runs this procedure ticket after ticket.
