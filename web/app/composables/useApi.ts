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
export type App = components['schemas']['App']
export type AppInput = components['schemas']['AppInput']
export type RetrievedChunk = components['schemas']['RetrievedChunk']
export type ChatMessageEvent = components['schemas']['ChatMessageEvent']
export type ChatMessageEndEvent = components['schemas']['ChatMessageEndEvent']
export type ChatErrorEvent = components['schemas']['ChatErrorEvent']
type ErrorBody = components['schemas']['Error']['error']
type FieldError = components['schemas']['FieldError']

export const useApi = () => useNuxtApp().$api

export const useUser = () => useState<User | null>('user', () => null)

// openapi-fetch hands back whatever the body was: our JSON, or text/HTML from a proxy (a dev 502, say).
const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null

export const errorBody = (error: unknown): ErrorBody | undefined =>
  isObject(error) && isObject(error.error) ? (error.error as ErrorBody) : undefined

// A 422 goes under its fields; anything else is a toast with the message and the request id.
// Uses $i18n rather than useI18n() so route middleware can call it too.
export function useApiErrors() {
  const nuxtApp = useNuxtApp()
  const { t, te } = nuxtApp.$i18n
  // vueApp context lets useToast's inject() work outside a component's setup.
  const toast = nuxtApp.vueApp.runWithContext(useToast)
  return (error: unknown, form?: { setErrors: (errors: { name: string, message: string }[]) => void }) => {
    if (form && isObject(error) && Array.isArray(error.errors)) {
      form.setErrors((error.errors as FieldError[]).map(e => ({
        name: e.field,
        message: te(`validation.${e.code}`) ? t(`validation.${e.code}`) : e.message,
      })))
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
