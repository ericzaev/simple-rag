---
name: ticket-loop
description: Work RAG-core tickets one after another (build, verify, review, commit, next) until the frontier is empty or a ticket needs the user.
disable-model-invocation: true
---

Read `.claude/skills/orchestrate/SKILL.md` and run its procedure, steps 1 to 6, with the argument `next`. Then do it again, and keep looping.

Before each new ticket, re-read the issue files. The ticket you just closed may have unblocked new ones, and the **frontier** is recomputed from the files every time, never from memory.

## Stop when

- the frontier is empty: report that every ticket is done, or name the tickets still blocked and their open blockers;
- a ticket stops for the user in any step (an open contract gap, a criterion that won't pass, important review findings after two rounds). Leave that ticket `in-progress`, uncommitted, and report what it needs.

## After each ticket

Print one line before starting the next: `NN done: <what now works>; unblocked: <ticket numbers>`. The full report comes once, when the loop stops: the tickets done (with their commits), any deviations from the spec, and the nits collected in ticket Comments.
