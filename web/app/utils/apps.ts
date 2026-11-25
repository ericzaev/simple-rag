import { z } from 'zod'

// Mirrors AppInput in api/openapi.yaml.
export function appSchema(t: (key: string) => string) {
  const num = () => z.number({ error: t('validation.required') })
  const range = (min: number, max: number) => num().min(min, t('validation.out_of_range')).max(max, t('validation.out_of_range'))
  const int = (min: number, max: number) => range(min, max).int(t('validation.invalid_type'))
  return z.object({
    name: z.string().trim().min(1, t('validation.required')).max(200, t('validation.too_long')),
    description: z.string(),
    system_prompt: z.string().max(20000, t('validation.too_long')),
    chat_model_id: z.string().min(1, t('validation.required')),
    temperature: range(0, 2),
    max_tokens: int(1, 1_000_000),
    history_window: int(0, 100),
    top_k: int(1, 50),
    not_found_reply: z.string().trim().min(1, t('validation.required')).max(2000, t('validation.too_long')),
    knowledge_base_ids: z.array(z.string()).max(50, t('validation.too_long')),
    categories: z.array(z.object({
      // One line: no newline, tab or other control character.
      name: z.string().trim().min(1, t('validation.required')).max(100, t('validation.too_long')).regex(/^\P{Cc}*$/u, t('validation.invalid_format')),
      description: z.string().trim().min(1, t('validation.required')).max(1000, t('validation.too_long')),
      knowledge_base_ids: z.array(z.string()).min(1, t('apps.categories.kbRequired')).max(50, t('validation.too_long')),
      // Field and operator come from pickers; the server checks them against the Knowledge Bases' schemas.
      filter: z.array(z.object({
        field: z.string().min(1, t('validation.required')),
        op: z.enum(['eq', 'gt', 'gte', 'lt', 'lte', 'contains']),
        value: z.unknown().refine(v => !isBlank(v), t('validation.required')),
      })).max(20, t('validation.too_long')),
    })).max(50, t('validation.too_long')).superRefine((cats, ctx) => {
      // Unique within the App, ignoring case.
      const seen = new Set<string>()
      cats.forEach((c, i) => {
        const key = c.name.trim().toLowerCase()
        if (key && seen.has(key)) ctx.addIssue({ code: 'custom', path: [i, 'name'], message: t('validation.taken') })
        seen.add(key)
      })
    }),
    // Null: the chat Model classifies.
    classification_model_id: z.string().nullable(),
    // Null: search all the App's Knowledge Bases when no Category fits.
    no_category_reply: z.string().trim().min(1, t('validation.required')).max(2000, t('validation.too_long')).nullable(),
    // Voice input is on when set; null turns it off.
    speech_to_text_model_id: z.string().nullable(),
    suggested_questions: z.boolean(),
  })
}

// Pre-filled on create (the Main mockup's values): every generation setting is required by the API.
export const appDefaults = { temperature: 0.2, max_tokens: 1024, history_window: 6, top_k: 5 } as const
