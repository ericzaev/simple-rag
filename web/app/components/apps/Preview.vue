<script setup lang="ts">
import { EventSourceParserStream } from 'eventsource-parser/stream'

// The Preview (Main mockup): asks the saved App a question and streams the answer.
// nuxt skill, Chat streaming: POST through the typed client as a stream (EventSource cannot POST),
// parse the SSE, and abort on Stop, Clear or unmount.
const props = defineProps<{ appId: string }>()

const { t, te, locale } = useI18n()
const api = useApi()

type Turn = {
  question: string
  answer: string
  state: 'streaming' | 'done' | 'interrupted' | 'failed'
  end?: ChatMessageEndEvent
  failure?: { text: string, requestId?: string }
}
const turns = ref<Turn[]>([])
const question = ref('')
const streaming = ref(false)
let controller: AbortController | undefined

// A JSON error before the stream or an SSE `error` event. Like useApiErrors: a known code in the UI
// language plus the request id; upstream_error keeps the provider's reason, which is worth reading in full.
function failure(body?: { code: string, message: string, request_id?: string }): Turn['failure'] {
  if (!body) return { text: t('errors.unknown') }
  const text = body.code !== 'upstream_error' && te(`errors.${body.code}`) ? t(`errors.${body.code}`) : body.message
  return { text, requestId: body.request_id }
}

async function ask() {
  const q = question.value.trim()
  if (!q || q.length > 4000 || streaming.value) return
  turns.value.push({ question: q, answer: '', state: 'streaming' })
  const turn = turns.value.at(-1)!
  question.value = ''
  controller = new AbortController()
  streaming.value = true
  try {
    const { data, error } = await api.POST('/api/apps/{id}/preview', {
      params: { path: { id: props.appId } },
      body: { question: q },
      parseAs: 'stream',
      signal: controller.signal,
    })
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
      if (value.event === 'message') turn.answer += (payload as ChatMessageEvent).text
      else if (value.event === 'message_end') {
        turn.end = payload as ChatMessageEndEvent
        turn.answer = turn.end.answer
        turn.state = 'done'
      }
      else if (value.event === 'error') {
        turn.state = 'interrupted'
        turn.failure = failure(payload as ChatErrorEvent)
      }
    }
  }
  catch {
    // Stop, Clear, leaving the page, or a dropped connection: whatever arrived stays, marked interrupted.
  }
  finally {
    if (turn.state === 'streaming') turn.state = 'interrupted'
    streaming.value = false
    controller = undefined
  }
}

const stop = () => controller?.abort()
function clear() {
  stop()
  turns.value = []
}
onBeforeUnmount(stop)

function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return
  e.preventDefault()
  ask()
}

// The answer as text and citation markers, [2] or grouped [1, 3]. Each number in a marker links
// to its source once the citations are known.
const marker = /(\[\d+(?:\s*,\s*\d+)*\])/
const parts = (turn: Turn) => turn.answer.split(marker).filter(Boolean).map(text => ({
  text,
  refs: marker.test(text)
    ? text.match(/\d+/g)!.map(n => ({ n, cited: !!turn.end?.citations.some(c => String(c.n) === n) }))
    : undefined,
}))
const score = (s: number) => s.toFixed(2)
const num = (v: number) => v.toLocaleString(locale.value)
</script>

<template>
  <section :aria-label="t('apps.preview.title')" class="flex min-w-0 flex-col rounded-md border border-default bg-card shadow-card">
    <div class="flex items-center gap-3 border-b border-default py-2 ps-5 pe-3">
      <h2 class="text-base font-medium text-highlighted">{{ t('apps.preview.title') }}</h2>
      <UBadge color="neutral" variant="subtle">{{ t('apps.preview.notLogged') }}</UBadge>
      <UButton variant="link" class="ms-auto" :disabled="!turns.length" @click="clear">{{ t('apps.preview.clear') }}</UButton>
    </div>

    <div class="flex flex-col gap-4 p-5" aria-live="polite">
      <p v-if="!turns.length" class="py-6 text-center text-[13px] text-muted">{{ t('apps.preview.empty') }}</p>

      <template v-for="(turn, i) in turns" :key="i">
        <div class="max-w-[80%] self-end whitespace-pre-wrap rounded-md bg-clarity-50 px-3.5 py-2.5 text-clarity-900">{{ turn.question }}</div>

        <UAlert
          v-if="turn.state === 'failed'"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :title="t('apps.preview.failed')"
          :description="[turn.failure?.text, turn.failure?.requestId && t('errors.requestId', { id: turn.failure.requestId })].filter(Boolean).join(' ')"
          role="alert"
        />

        <div v-else class="flex gap-3">
          <span class="flex size-8 flex-none items-center justify-center rounded-full bg-nav text-toned" aria-hidden="true">
            <UIcon name="i-lucide-bot" class="size-[18px]" />
          </span>
          <div class="flex min-w-0 flex-1 flex-col gap-3">
            <p v-if="turn.state === 'streaming' && !turn.answer" class="flex items-center gap-2 text-muted">
              <UIcon name="i-lucide-loader-circle" class="size-4 animate-spin motion-reduce:animate-none" />
              {{ t('apps.preview.searching') }}
            </p>
            <p v-else class="whitespace-pre-wrap break-words">
              <template v-for="(p, j) in parts(turn)" :key="j">
                <span v-if="p.refs" class="text-xs font-semibold">[<template v-for="(r, k) in p.refs" :key="k"><template v-if="k">, </template><a v-if="r.cited" :href="`#src-${i}-${r.n}`" class="link">{{ r.n }}</a><template v-else>{{ r.n }}</template></template>]</span>
                <template v-else>{{ p.text }}</template>
              </template>
              <span v-if="turn.state === 'streaming'" class="ms-0.5 inline-block h-4 w-1.5 animate-pulse bg-primary align-middle motion-reduce:animate-none" aria-hidden="true" />
            </p>

            <div v-if="turn.state === 'interrupted' || turn.end?.no_context" class="flex flex-wrap items-center gap-2">
              <UBadge v-if="turn.state === 'interrupted'" color="warning" variant="subtle">{{ t('apps.preview.interrupted') }}</UBadge>
              <UBadge v-if="turn.end?.no_context" color="error" variant="subtle">{{ t('apps.preview.noContext') }}</UBadge>
              <span v-if="turn.failure" class="text-xs text-failure">
                {{ turn.failure.text }}
                <template v-if="turn.failure.requestId">{{ t('errors.requestId', { id: turn.failure.requestId }) }}</template>
              </span>
              <span v-else-if="turn.end?.no_context" class="text-xs text-muted">{{ t('apps.preview.noContextHint') }}</span>
            </div>

            <div v-if="turn.end?.citations.length" class="rounded-md border border-default">
              <div class="border-b border-default bg-default px-3 py-1.5 text-xs font-semibold text-toned">{{ t('apps.preview.sources') }}</div>
              <div
                v-for="c in turn.end.citations"
                :id="`src-${i}-${c.n}`"
                :key="c.n"
                class="flex gap-2.5 border-b border-default px-3 py-2 text-[13px] last:border-b-0"
              >
                <span class="font-semibold text-primary">{{ c.n }}</span>
                <div class="min-w-0 flex-1">
                  <ULink :to="`/documents/${c.document_id}`" raw class="font-medium">{{ c.document_title }}</ULink>
                  <div class="line-clamp-2 text-xs text-muted">{{ c.text }}</div>
                </div>
                <span class="text-xs tabular-nums text-toned">{{ score(c.score) }}</span>
              </div>
            </div>
          </div>
        </div>

        <details v-if="turn.end" :open="i === turns.length - 1" class="rounded-md border border-default">
          <summary class="cursor-pointer bg-default px-3.5 py-2.5 text-[13px] font-semibold">{{ t('apps.preview.trace') }}</summary>
          <dl class="grid grid-cols-[minmax(0,140px)_minmax(0,1fr)] text-[13px] sm:grid-cols-[170px_minmax(0,1fr)]">
            <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('apps.preview.chunks') }}</dt>
            <dd class="min-w-0 border-t border-default px-3.5 py-2">
              <span v-if="!turn.end.trace?.chunks.length" class="text-muted">{{ t('apps.preview.noChunks') }}</span>
              <ol v-else class="flex flex-col gap-2">
                <li v-for="c in turn.end.trace.chunks" :key="c.chunk_id" class="flex gap-2.5">
                  <span class="font-semibold text-primary">{{ c.n }}</span>
                  <div class="min-w-0 flex-1">
                    <div class="font-medium">{{ c.document_title }}</div>
                    <div class="line-clamp-2 text-xs text-muted">{{ c.text }}</div>
                  </div>
                  <span class="text-xs tabular-nums text-toned">{{ score(c.score) }}</span>
                </li>
              </ol>
            </dd>
            <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('apps.preview.tokens') }}</dt>
            <dd class="border-t border-default px-3.5 py-2 tabular-nums">
              <template v-if="turn.end.usage">{{ t('apps.preview.usage', { prompt: num(turn.end.usage.prompt_tokens), completion: num(turn.end.usage.completion_tokens), total: num(turn.end.usage.total_tokens) }) }}</template>
              <span v-else class="text-muted">{{ t(turn.end.no_context ? 'apps.preview.noChatCall' : 'apps.preview.noUsage') }}</span>
            </dd>
            <template v-if="turn.end.trace">
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('apps.preview.timing') }}</dt>
              <dd class="border-t border-default px-3.5 py-2 tabular-nums">
                {{ t('apps.preview.timingValue', { retrieval: num(turn.end.trace.retrieval_ms), generation: num(turn.end.trace.generation_ms) }) }}
              </dd>
            </template>
          </dl>
        </details>
      </template>
    </div>

    <form class="mt-auto flex items-end gap-2 border-t border-default px-4 py-3" @submit.prevent="ask">
      <label for="preview-question" class="sr-only">{{ t('apps.preview.question') }}</label>
      <UTextarea
        id="preview-question"
        v-model="question"
        :rows="2"
        :maxlength="4000"
        :placeholder="t('apps.preview.placeholder')"
        :ui="{ base: 'rounded-md border border-line px-2.5 py-2 text-sm break-normal' }"
        class="min-w-0 flex-1"
        @keydown="onKeydown"
      />
      <UButton v-if="streaming" color="neutral" variant="outline" icon="i-lucide-square" class="h-11" @click="stop">{{ t('apps.preview.stop') }}</UButton>
      <UButton v-else type="submit" class="h-11" :disabled="!question.trim()">{{ t('apps.preview.send') }}</UButton>
    </form>
  </section>
</template>
