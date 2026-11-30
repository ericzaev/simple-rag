# 23: System Prompt templates

**What to build:** An App's prompt can be a template in Go `text/template` syntax. An Admin uses it to put the question, today's date, the Category and the retrieved Chunks wherever they want in the prompt, and to choose how each Chunk is laid out. An App whose prompt uses no template syntax behaves exactly as it does today.

**Blocked by:** None (can start immediately)

**Status:** done

- [x] The prompt is parsed with `text/template` and `Option("missingkey=zero")` when the App is saved (whole-App PUT/POST). A parse error is a 400 that names the field and the template's line, and the App form shows it on the prompt field
- [x] Template data is a fixed struct, never a free map:
  - `.Question`: the User's question as asked;
  - `.Date`: today's date, in the same format Classification uses;
  - `.Category`: the chosen Category's name, empty when Classification did not run;
  - `.Context`: the rules and the numbered context, as `prompt()` writes them today;
  - `.Chunks`: one entry per context Chunk, with `.N` (its `[n]` number), `.Title`, `.Meta` (`map[string]string` by Metadata Field key, values formatted as `metadataLine` formats them) and `.Text` (Image markers included). For a collapsed Chunk, `.Title` and `.Meta` come from its best-ranked Document
- [x] One template function: `default`, e.g. `{{ default "#" .Meta.link }}`, which returns its first argument when the second is empty. Nothing else is added to the FuncMap
- [x] `.Context` reaches the template as a random placeholder, and the result's placeholder is then replaced with the real context. When the result has no placeholder and the template never read `.Chunks`, the context is appended after it, as now; when it read `.Chunks` (e.g. `.Chunks` is a method on the data that records the call), only the rules are appended, so Chunks are not sent twice. Chunk text never runs through the template engine
- [x] The citation and Image rules are part of the system message whether or not the template uses `.Context`, so `[n]` citations, `cited()` and Image marker checks keep working when the Admin lays out `.Chunks` themselves
- [x] The rendered prompt (before the context is put in) is capped at 32 KiB, and rendering stops at the cap. A template that fails at render time or hits the cap fails the answer the way a provider error does: logged with the App id, and shown in the Preview trace
- [x] The Preview trace shows the rendered system message
- [x] The Classification, Standalone Question and Suggested Questions prompts are unchanged

## Notes

- `text/template` over a Jinja engine (gonja, pongo2): Dify prompts don't need to be pasted in unchanged, so a dependency is not worth it. `missingkey=zero` plus `default` cover Jinja's `default` filter, which is the part of Jinja prompts use most.
- A user's question is a value in the data, never parsed, so `{{ }}` typed into chat is plain text.
- The test is a port of the Dify example (`Kazlogistics.yml`'s `jinja2_text`):
  ```gotemplate
  {{ range .Chunks }}
  ###### [{{ .N }}] [{{ default "Без названия" .Title }}]({{ default "#" .Meta.link }})
  {{ .Text }}
  ---
  {{ else }}
  По вашему запросу ничего не найдено.
  {{ end }}
  ```
- Left out until someone asks:
  - caller-supplied variables (`inputs` on `V1NewMessage`, a per-App variable list, a form in the UI);
  - `.User` (users have only an email) and `.EndUser` (an opaque caller id);
  - more template functions;
  - templates for the Classification, Standalone Question and Suggested Questions prompts;
  - a separate "render preview" endpoint (the Preview trace shows the result).

## Comments

**Built.**
- `apps/prompt.go` is the template's home: `PromptData`, `PromptChunk`, `ParsePrompt` (`text/template`, `missingkey=zero`, one function `default`), `RenderPrompt` (a writer capped at 32 KiB), and `CheckPrompt` (parse, then render on one sample Chunk).
- `CheckPrompt` runs on App save (whole-App PUT/POST), so a misspelt field like `{{ .Questoin }}` is rejected then, not at answer time.
- `chat.(*Turn).prompt`:
  - `.Context` and each Chunk's `.Text` reach the template as random placeholders. The real text goes in after rendering, so Chunk text never runs through the engine and does not count toward the cap.
  - Each placeholder is replaced where it first appears; later copies are dropped.
  - If `.Context` is in the output, the rules and context go there. When some `.Text` is also laid out, only the rules go there.
  - With no `.Context`: if some `.Text` is in the output, only the rules are appended; otherwise the full context is, as before.
  - A plain prompt gives a byte-identical system message.
- Render failure or cap: no chat call, the answer is saved empty and `interrupted`, an SSE `error` with `prompt_error` and a fixed message, and a Warn log with `app_id` that carries the details.
- `PreviewTrace.system_message` is the system message as sent (Preview only, never stored).
- UI:
  - the parse error shows on the prompt field through the existing 422 handling;
  - a «Переменные шаблона» disclosure under the field lists the variables;
  - the trace has a collapsed «Системное сообщение» row;
  - `errors.prompt_error` is in ru and en.

**Tests.** `chat/prompt_test.go`, all through the HTTP seam with the fake OpenAI server, covers:
- a plain prompt being byte-identical, and the trace's `system_message`;
- `.Context` placement, with a `{{ }}` in the question staying literal;
- `.Category`;
- the Dify example (`range .Chunks`, `default`, rules only);
- reading `.Chunks` without `.Text` (full context);
- Chunk text not capped or rendered, and every placeholder going in once;
- parse or render errors and the cap rejected at save (POST and PUT);
- the cap on real data failing the answer with no details;
- stored prompts from before templates (`{{имя}}`, `{{.company}}`) sent as plain text.

**Deviations.**
- A prompt rejected on save is a 422 with the repo's field-error shape, not a 400.
- A render failure is shown in the Preview as the `prompt_error` error event, the way a provider error is, not inside the trace (there is no `message_end`). The details are only in the log, so End Users never see fragments of the prompt.
- Added after review round 1:
  - `.Text` is a placeholder;
  - the save renders the prompt on a sample Chunk;
  - a stored prompt that fails `CheckPrompt` is sent as plain text, as before (a Warn on each answer).
- The ticket's spec was amended before dispatch: when the template lays out Chunk text, only the rules are appended, so Chunks are not sent twice.

**Nits to pick up later.**
- The sample Chunk has only one entry, so `{{ (index .Chunks 1).Title }}` is rejected at save. A template that fails only with several Chunks gets through and fails at answer time.
- If only some Chunks' `.Text` is laid out, the skipped Chunks are never sent, but `cited()` still accepts their `[n]`.
- With Chunks laid out, the rules still say "the context below".
- An old prompt that fails `CheckPrompt` logs a Warn on every answer.
- The Preview gets no trace for a `prompt_error`.
- The `Form.vue` hint says "without .Context, what was found follows the prompt" and leaves out the rules-only case.
- `Trace.vue` counts UTF-16 units for «Показать (N симв.)».
- The title and Metadata walk in `Turn.prompt` repeats the one in `contextEntries`.
- No test covers a collapsed Chunk's `.Title`/`.Meta`, or Image markers in `.Text`.
- The template variable set is listed in five places: the Go types, `openapi.yaml`, `Form.vue`, and the two locale files.
- Unrelated, seen in review: the App logs' average latency includes the Suggested Questions call (`queries/chat.sql`).
