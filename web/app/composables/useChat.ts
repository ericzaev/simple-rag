import { EventSourceParserStream } from 'eventsource-parser/stream'
import type { components } from '~/types/api'

type Schemas = components['schemas']
export type Message = Schemas['Message']
export type Feedback = Schemas['Feedback']
export type ChatApp = Schemas['ChatApp']
export type ConversationSummary = Schemas['ConversationSummary']
export type LogConversationSummary = Schemas['LogConversationSummary']
export type LogConversation = Schemas['LogConversation']

// One question and its answer, as the Preview, Member chat and logs show them.
export type ChatTurn = {
  question: string
  answer: string
  state: 'streaming' | 'done' | 'interrupted' | 'failed'
  citations: RetrievedChunk[]
  noContext: boolean
  messageId?: string // the answer Message, known from `start` on
  feedback?: Feedback | null
  trace?: Schemas['PreviewTrace']
  usage?: Schemas['TokenUsage'] | null
  // From `message_end`: null when Classification did not run (or no Category fit, for `category`).
  category?: string | null
  standaloneQuestion?: string | null
  // Suggested Questions, from the `suggestions` event or the saved answer; shown under the last answer only.
  suggestions?: string[]
  failure?: { text: string, requestId?: string }
}

type ErrorLike = { code: string, message: string, request_id?: string }

// A JSON error before the stream or an SSE `error` event. Like useApiErrors: a known code in the UI
// language plus the request id; upstream_error keeps the provider's reason, which is worth reading in full.
export function useChatFailure() {
  const { t, te } = useI18n()
  return (body?: ErrorLike): ChatTurn['failure'] => {
    if (!body) return { text: t('errors.unknown') }
    const text = body.code !== 'upstream_error' && te(`errors.${body.code}`) ? t(`errors.${body.code}`) : body.message
    return { text, requestId: body.request_id }
  }
}

// Saved Messages (oldest first, question then answer) as turns. An answer missing after a question
// (the server never saved one) shows as interrupted.
export function messagesToTurns(messages: Message[]): ChatTurn[] {
  const turns: ChatTurn[] = []
  for (const m of messages) {
    if (m.role === 'question') {
      turns.push({ question: m.content, answer: '', state: 'interrupted', citations: [], noContext: false })
      continue
    }
    const turn = turns.at(-1)
    if (!turn || turn.messageId) continue
    Object.assign(turn, {
      answer: m.content,
      state: m.interrupted ? 'interrupted' : 'done',
      citations: m.citations,
      noContext: m.no_context,
      messageId: m.id,
      feedback: m.feedback,
      trace: m.trace,
      usage: m.usage ?? null,
      suggestions: m.suggestions,
    })
  }
  return turns
}

type Send = (question: string, signal: AbortSignal) => Promise<{ data?: ReadableStream | null, error?: unknown }>

// nuxt skill, Chat streaming: POST through the typed client as a stream (EventSource cannot POST),
// parse the SSE, and abort on stop or unmount. `send` makes the request; `onStart` gets the `start` event.
export function useChat(send: Send, onStart?: (e: Schemas['ChatStartEvent']) => void) {
  const failure = useChatFailure()
  const turns = ref<ChatTurn[]>([])
  const streaming = ref(false)
  let controller: AbortController | undefined

  // Starts the answer and returns at once; false when the question can't be sent (empty, too long, busy).
  function ask(question: string) {
    const q = question.trim()
    if (!q || q.length > 4000 || streaming.value) return false
    // The last answer may still be waiting for its Suggested Questions: nobody wants them now.
    controller?.abort()
    turns.value.push({ question: q, answer: '', state: 'streaming', citations: [], noContext: false })
    const c = (controller = new AbortController())
    streaming.value = true
    run(q, turns.value.at(-1)!, c)
    return true
  }

  // The answer is done at `message_end`, and the User may ask again from then on. The stream is still
  // read to its close, for the `suggestions` event that may follow.
  async function run(q: string, turn: ChatTurn, c: AbortController) {
    try {
      const { data, error } = await send(q, c.signal)
      if (!data) {
        turn.state = 'failed'
        turn.failure = failure(errorBody(error))
        return
      }
      const events = data.pipeThrough(new TextDecoderStream()).pipeThrough(new EventSourceParserStream()).getReader()
      for (;;) {
        const { value, done } = await events.read()
        if (done) break
        const payload = JSON.parse(value.data)
        if (value.event === 'start') {
          turn.messageId = (payload as Schemas['ChatStartEvent']).message_id
          turn.feedback = null
          onStart?.(payload)
        }
        else if (value.event === 'message') turn.answer += (payload as ChatMessageEvent).text
        else if (value.event === 'suggestions') {
          const s = payload as Schemas['ChatSuggestionsEvent']
          turn.suggestions = s.suggestions
          if (s.trace && turn.trace) turn.trace.suggestions = s.trace // Preview only
        }
        else if (value.event === 'message_end') {
          const end = payload as ChatMessageEndEvent
          Object.assign(turn, {
            answer: end.answer,
            citations: end.citations,
            noContext: end.no_context,
            usage: end.usage,
            trace: end.trace,
            category: end.category,
            standaloneQuestion: end.standalone_question,
            state: 'done',
          })
          streaming.value = false
        }
        else if (value.event === 'error') {
          turn.state = 'interrupted'
          turn.failure = failure(payload as ChatErrorEvent)
        }
      }
    }
    catch {
      // Stop, leaving the page, or a dropped connection: whatever arrived stays, marked interrupted.
      // An answer that had ended (the next question cancelled its wait for Suggested Questions) stays done.
    }
    finally {
      if (turn.state === 'streaming') {
        turn.state = 'interrupted'
        // The server saves a cut-off answer only once it notices the disconnect, so rating it now
        // could 404: no Feedback until the Conversation is read again.
        turn.messageId = undefined
      }
      if (controller === c) { // not replaced by the next question meanwhile
        streaming.value = false
        controller = undefined
      }
    }
  }

  const stop = () => controller?.abort()
  onScopeDispose(stop)
  return { turns, streaming, ask, stop }
}
