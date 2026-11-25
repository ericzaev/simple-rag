---
name: uiux
description: UI/UX rules for this repo: Clarity-style tokens, status colors, Russian UI terms for glossary concepts, interaction patterns for lists, forms, async work, destructive actions and secrets. Load before designing, building or reviewing any screen.
---

The visual target is the mockups in `docs/design/` (each screen mapped to tickets in its README). This file holds the rules behind them, so new screens look like they belong.

## Tokens

| Token | Value |
|---|---|
| Action (primary) | `#0072A3`, hover `#004A70` |
| Header background | `#25333D`, text `#FAFAFA` |
| Vertical nav | background `#EEEEEE`, active item `#D8E3E9`, border `#CCCCCC` |
| Page background / card | `#FAFAFA` / `#FFFFFF`, border `#CCCCCC`, shadow `0 3px 0 0 #DDDDDD`, radius 3px |
| Text | `#313131` body, `#454545` labels, `#565656` secondary (the lightest grey allowed for text on white) |
| Font | Montserrat (stands in for Clarity City) |
| Type | h1 32px weight 300; card title 16px weight 500; body 14px line-height 1.6; label 12px weight 600; meta 11–12px |
| Buttons | 36px tall (44px for touch-critical ones), uppercase, 12px, weight 600, letter-spacing 0.12em |
| Inputs | underline only (`1px #B3B3B3`), dashed when read-only, `2px #C92100` when invalid |
| Spacing | content padding 24px 36px, 24px between cards, 16–20px inside them |

## Status colors

Each status maps to one badge kind everywhere in the app:

| Meaning | Badge (border / bg / text) | Used for |
|---|---|---|
| success | `#60B515` / `#DFF0D0` / `#266900` | ready, published, connected, active |
| info | `#49AFD9` / `#E1F1F6` / `#004A70` | transcribing, indexing, re-indexing, Knowledge Base chips, Admin role |
| warning | `#EFC006` / `#FEF3B5` / `#5C3600` | needs metadata, invited, retry without filters |
| danger | `#F54F47` / `#F5DBD9` / `#A32100` | failed, connection error, no_context |
| neutral | `#B3B3B3` / `#F2F2F2` / `#454545` | queued, draft, Member role, static filters |
| off | `#B3B3B3` / `#FFFFFF` / `#565656` | disabled Document or Chunk, revoked key, deactivated User |

## Russian UI terms

UI copy uses these terms for glossary concepts, and code uses the glossary's English names.

| Glossary | UI (ru) |
|---|---|
| Knowledge Base | база знаний |
| Document | документ |
| Chunk | Chunk |
| Image | картинка |
| Transcript / Document Status `transcribing` | транскрипт / «Расшифровывается» |
| Metadata Field / Metadata | поле метаданных / метаданные |
| System Field | системное поле |
| App / Published App | приложение / опубликовано |
| Category / Classification | категория / классификация |
| Standalone Question | Standalone Question (Preview and logs only) |
| Preview | Preview |
| Conversation / Message | разговор / сообщение |
| Suggested Question | предложенный вопрос |
| Feedback | оценка |
| Model Provider / Model | провайдер моделей / модель |
| API Key | API-ключ |
| Admin / Member / End User | Admin / Member / End User |

## Interaction patterns

- **Lists**: every table has an empty state with the primary action ("Загрузить файлы"). Right-align numbers with tabular figures. Dates show as `сегодня, 10:05` or `вчера, 18:40` for the last two days and `12.03.2024` otherwise. Filters sit above the table and the pager below it.
- **Async work**: a Document or re-index is never shown as done before the server says so. Show the status badge and update it in place. A long job also shows a progress bar with "поиск работает по старой коллекции" so nobody waits for it.
- **Errors**: put a field error under its field (from the 422), and a page-level problem in a `UAlert` above the content with the action that fixes it ("Показать", "Проверить"). A failed Document shows its reason in the table row.
- **Duplicates**: a 409 says "уже загружен" and links to the existing Document. There is no "upload anyway".
- **Destructive actions**: delete and revoke go through a confirm dialog that names the object and what goes with it ("удалит Chunk, картинки и векторы"). Disabling is the reversible alternative, and it sits next to delete.
- **Secrets**: a new API Key is shown once in a read-only field with a copy button and the warning that it won't be shown again. After that only its prefix is shown. Provider keys show only as masks.
- **Read-only fields** (key, type, System Fields) look different from editable ones and say why ("не меняется").
- **Transparency for Admins**: Preview and logs always show Category, filters (with their source: category, LLM or API), Standalone Question, Chunks with scores, retries and timing. Members see answers, sources and images only.
- **Chat**: the answer streams in. Sources are numbered and match the `[n]` markers. Images appear inside the answer where the model put them, and 👍/👎 sit under every answer.

## Accessibility and responsiveness

Use real `button`, `a`, `label`+`input`; give icon-only buttons an `aria-label`; keep contrast at 4.5:1 or more (`#565656` is the floor on white); touch targets are 44px. At phone width the vertical nav stacks above the content, toolbars wrap, and wide tables scroll inside their own box.
