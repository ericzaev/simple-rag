import type { components } from '~/types/api'

export type User = components['schemas']['User']
export type Provider = components['schemas']['Provider']
export type Model = components['schemas']['Model']
export type ModelUsage = components['schemas']['ModelUsage']
export type ConnectionTestResult = components['schemas']['ConnectionTestResult']
export type KnowledgeBase = components['schemas']['KnowledgeBase']
// Not `Document`: that name is the DOM's global type.
export type KbDocument = components['schemas']['Document']
export type Chunk = components['schemas']['Chunk']
export type ChunkPatch = components['schemas']['ChunkPatch']
export type App = components['schemas']['App']
export type AppInput = components['schemas']['AppInput']
export type RetrievedChunk = components['schemas']['RetrievedChunk']
export type MetadataField = components['schemas']['MetadataField']
export type MetadataFieldType = components['schemas']['MetadataFieldType']
export type Metadata = components['schemas']['Metadata']
export type MetadataCondition = components['schemas']['MetadataCondition']
export type ChatMessageEvent = components['schemas']['ChatMessageEvent']
export type ChatMessageEndEvent = components['schemas']['ChatMessageEndEvent']
export type ChatErrorEvent = components['schemas']['ChatErrorEvent']
type ErrorBody = components['schemas']['Error']['error']
export type FieldError = components['schemas']['FieldError']
export type ApiKey = components['schemas']['ApiKey']
export type ApiKeyList = components['schemas']['ApiKeyList']
export type NewApiKey = components['schemas']['NewApiKey']
export type CreatedApiKey = components['schemas']['CreatedApiKey']

export const useApi = () => useNuxtApp().$api

export const useUser = () => useState<User | null>('user', () => null)

// openapi-fetch hands back whatever the body was: our JSON, or text/HTML from a proxy (a dev 502, say).
const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null

export const errorBody = (error: unknown): ErrorBody | undefined =>
  isObject(error) && isObject(error.error) ? (error.error as ErrorBody) : undefined

// nuxt skill, Errors: a 409 duplicate links to the existing object. The id, or undefined for any other error.
export const duplicateOf = (error: unknown) => {
  const body = errorBody(error)
  return body?.code === 'duplicate' ? body.existing_id : undefined
}

// A 422's field errors, or undefined for any other error.
export const fieldErrors = (error: unknown): FieldError[] | undefined =>
  isObject(error) && Array.isArray(error.errors) ? (error.errors as FieldError[]) : undefined

type Translate = { t: (key: string) => string, te: (key: string) => boolean }
// A 422 field error in the UI language, or the server's message for a code the UI doesn't know.
export const fieldMessage = ({ t, te }: Translate, e: FieldError) =>
  te(`validation.${e.code}`) ? t(`validation.${e.code}`) : e.message

// A 422 goes under its fields; anything else is a toast with the message and the request id.
// Uses $i18n rather than useI18n() so route middleware can call it too.
export function useApiErrors() {
  const nuxtApp = useNuxtApp()
  const i18n = nuxtApp.$i18n
  const { t, te } = i18n
  // vueApp context lets useToast's inject() work outside a component's setup.
  const toast = nuxtApp.vueApp.runWithContext(useToast)
  return (error: unknown, form?: { setErrors: (errors: { name: string, message: string }[]) => void }) => {
    const fields = fieldErrors(error)
    if (form && fields) {
      // An error on one element of a list (`knowledge_base_ids.2`, `categories.0.knowledge_base_ids.1`)
      // goes under the list's field: UForm drops errors whose name no field has.
      form.setErrors(fields.map(e => ({ name: e.field.replace(/\.\d+$/, ''), message: fieldMessage(i18n, e) })))
      return
    }
    const body = errorBody(error)
    if (body?.code === 'forbidden') return // the api plugin already showed it and re-read the role
    toast.add({
      color: 'error',
      title: body?.code && te(`errors.${body.code}`) ? t(`errors.${body.code}`) : (body?.message ?? t('errors.unknown')),
      description: body?.request_id ? t('errors.requestId', { id: body.request_id }) : undefined,
    })
  }
}
