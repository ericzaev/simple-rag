## Agent skills

### Issue tracker

Issues live as local markdown files under `.scratch/<feature>/`. See `docs/agents/issue-tracker.md`.

### Triage labels

Default labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.

### Agents

Ticket work runs through `/orchestrate` (one ticket: dispatch the `backend` and `frontend` subagents from `.claude/agents/`, verify, review, commit) or `/ticket-loop` (the same, ticket after ticket).
