import { z } from 'zod'
import type { Metadata, MetadataCondition, MetadataField, MetadataFieldType } from '~/composables/useApi'

export const metadataTypes: MetadataFieldType[] = ['text', 'number', 'date', 'select', 'multi_select', 'boolean']
export const hasOptions = (type: MetadataFieldType) => type === 'select' || type === 'multi_select'

// Glossary, System Field: every Document has these, read-only; their keys are taken and they filter
// like a field of the same type. `filename` is the Document's `file_name`.
export const systemFields: { key: string, type: MetadataFieldType }[] = [
  { key: 'title', type: 'text' },
  { key: 'filename', type: 'text' },
  { key: 'created_at', type: 'date' },
  { key: 'updated_at', type: 'date' },
  { key: 'external_id', type: 'text' },
]

// A Category's static filter (MetadataCondition): the operators each type accepts; text matches full-text only.
type Op = MetadataCondition['op']
const compare: Op[] = ['eq', 'gt', 'gte', 'lt', 'lte']
export const conditionOps: Record<MetadataFieldType, Op[]> = {
  text: ['contains'],
  number: compare,
  date: compare,
  select: ['eq'],
  multi_select: ['eq'],
  boolean: ['eq'],
}
// The Document list's filter (listDocuments `filter`): the same, and text also matches exactly.
export const listFilterOps: Record<MetadataFieldType, string[]> = { ...conditionOps, text: ['contains', 'eq'] }

// A form value that holds nothing: the field has no value.
export const isBlank = (v: unknown) =>
  v === undefined || v === null || Number.isNaN(v) || (typeof v === 'string' && v.trim() === '') || (Array.isArray(v) && !v.length)

// For a new Document: blanks are left out, so a missing required value makes it needs_metadata, not a 422.
export const filledMetadata = (fields: MetadataField[], state: Record<string, unknown>): Metadata =>
  Object.fromEntries(fields.filter(f => !isBlank(state[f.key])).map(f => [f.key, state[f.key]]))

// A merge patch from the form: filled values are set, and null only removes a value the Document had
// (sending null for a required field that never had one would be a 422 instead of needs_metadata).
export function metadataPatch(fields: MetadataField[], state: Record<string, unknown>, before: Metadata): Metadata {
  const patch: Metadata = filledMetadata(fields, state)
  for (const f of fields) {
    if (isBlank(state[f.key]) && f.key in before) patch[f.key] = null
  }
  return patch
}

// nuxt skill, Forms: the client-side check of a Metadata form, built from the schema at runtime and mirroring
// the server's rules (type, option keys, real YYYY-MM-DD dates, text up to 1000 characters). A blank value
// always passes, required or not: a required field left empty, or emptied (sent as null), is allowed and makes
// the Document needs_metadata, so the forms mark required fields and warn instead of refusing them.
export function metadataSchema(fields: MetadataField[], t: (key: string) => string) {
  const value = (f: MetadataField): z.ZodType => {
    const option = z.string().refine(k => f.options.some(o => o.key === k), t('validation.invalid_option'))
    switch (f.type) {
      case 'text': return z.string().max(1000, t('validation.too_long'))
      case 'number': return z.number({ error: t('validation.invalid_type') })
      case 'date': return z.string().refine(s => s === '' || isDate(s), t('validation.invalid_date'))
      case 'select': return option
      case 'multi_select': return z.array(option)
      case 'boolean': return z.boolean({ error: t('validation.invalid_type') })
    }
  }
  return z.object(Object.fromEntries(fields.map(f => [f.key, value(f).nullish()])))
}
// A real calendar day as YYYY-MM-DD (2024-02-30 is not).
function isDate(s: string) {
  const d = new Date(`${s}T00:00:00Z`)
  // Years 0001–9999, as the server takes them: four digits, and not 0000.
  return /^\d{4}-\d{2}-\d{2}$/.test(s) && !s.startsWith('0000') && !Number.isNaN(d.getTime()) && d.toISOString().startsWith(s)
}

type I18n = { t: (key: string, params?: Record<string, unknown>) => string, locale: string }

// A value for people: option keys become labels (when the options are given), dates and numbers in the UI locale.
export function formatMetadata({ t, locale }: I18n, type: MetadataFieldType, v: unknown, options: MetadataField['options'] = []): string {
  const label = (k: unknown) => options.find(o => o.key === k)?.label ?? String(k)
  switch (type) {
    case 'select': return label(v)
    case 'multi_select': return [v].flat().map(label).join(', ')
    case 'boolean': return t(v ? 'common.yes' : 'common.no')
    case 'number': return typeof v === 'number' ? v.toLocaleString(locale) : String(v)
    case 'date': {
      const d = new Date(`${v}T00:00:00`)
      return Number.isNaN(d.getTime()) ? String(v) : d.toLocaleDateString(locale, { day: '2-digit', month: '2-digit', year: 'numeric' })
    }
    default: return String(v)
  }
}

// A retrieved Document's Metadata in one line, "Контрагент: ООО «Ромашка» · Дата: 12.03.2024". Select values already arrive as labels.
export const metadataLine = (i18n: I18n, metadata: { label: string, type: MetadataFieldType, value: unknown }[]) => metadata
  .map(m => `${m.label}: ${formatMetadata(i18n, m.type, m.value)}`)
  .join(' · ')

// One listDocuments `filter` condition (`key:op:value`) and how it reads on its chip.
export interface FilterCondition { key: string, op: string, value: string, text: string }
export const filterParam = (c: FilterCondition) => `${c.key}:${c.op}:${c.value}`

// The field a condition is on, or a stand-in typed by its value when no loaded field has that key (so a date
// reads as text: callers keep the saved operator when the guessed type lacks it).
export const conditionField = (c: Pick<MetadataCondition, 'field' | 'value'>, fields: MetadataField[]): Pick<MetadataField, 'key' | 'label' | 'type' | 'options'> =>
  fields.find(f => f.key === c.field)
  ?? { key: c.field, label: c.field, type: typeof c.value === 'number' ? 'number' : typeof c.value === 'boolean' ? 'boolean' : 'text', options: [] }

// "Дата подписания ≥ 01.01.2024", "Контрагент содержит «Ромашка»".
export function conditionText(i18n: I18n, c: MetadataCondition, fields: MetadataField[]) {
  const f = conditionField(c, fields)
  const v = formatMetadata(i18n, f.type, c.value, f.options)
  return `${f.label} ${i18n.t(`documents.filter.ops.${c.op}`)} ${f.type === 'text' ? i18n.t('common.quoted', { name: v }) : v}`
}
