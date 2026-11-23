import { z } from 'zod'
import type { components } from '~/types/api'
import type { Model } from '~/composables/useApi'

type T = (key: string, named?: Record<string, unknown>) => string

export const separators = ['paragraph', 'line', 'sentence'] as const

// Pre-filled on create: every chunking setting is required by the API.
export const kbDefaults = { chunk_size: 500, chunk_overlap: 50, separator: 'paragraph', score_threshold: 0.35 } as const

// Mirrors KnowledgeBaseUpdate in api/openapi.yaml; create extends it with NewKnowledgeBase's embedding_model_id.
// Callers add `.refine(...overlapRule(t))` last, since zod cannot extend a refined object.
export function kbSchema(t: (key: string) => string) {
  const num = () => z.number({ error: t('validation.required') })
  const tokens = (min: number) => num().int(t('validation.invalid_type')).min(min, t('validation.out_of_range')).max(32768, t('validation.out_of_range'))
  return z.object({
    name: z.string().trim().min(1, t('validation.required')).max(200, t('validation.too_long')),
    description: z.string().max(2000, t('validation.too_long')),
    chunk_size: tokens(1),
    chunk_overlap: tokens(0),
    separator: z.enum(separators),
    score_threshold: num().min(0, t('validation.out_of_range')).max(1, t('validation.out_of_range')),
    speech_to_text_model_id: z.string().nullish(),
  })
}

export const overlapRule = (t: (key: string) => string) => [
  (s: { chunk_size: number, chunk_overlap: number }) => s.chunk_overlap < s.chunk_size,
  { path: ['chunk_overlap'] as string[], message: t('knowledgeBases.form.overlapTooBig') },
] as const


// The chunk-size warning in the UI language. The server computes it on every read; the UI can also
// check a chunk size still being edited. Unknown codes fall back to the server's English message.
export const exceedsLimit = (chunkSize: number, model?: Model) =>
  !!model?.max_input_tokens && chunkSize > model.max_input_tokens

export function warningText(t: T, w: components['schemas']['Warning'], chunkSize: number, model?: Model) {
  if (w.code === 'chunk_exceeds_model_limit' && model?.max_input_tokens) {
    return t('knowledgeBases.warnings.chunk_exceeds_model_limit', { size: chunkSize, max: model.max_input_tokens })
  }
  return w.message
}
