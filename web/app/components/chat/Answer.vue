<script setup lang="ts">
// One question and its answer (Main and Chat mockups): the question bubble, then the answer with its
// [n] markers linked to the numbered sources. The default slot sits under the answer (Feedback).
// `anchor` keeps the source ids unique on the page. `admin` adds what only Admins see (uiux skill,
// Transparency for Admins): sources link to their Document and show their score. `suggest` (the last
// answer only) shows its Suggested Questions as buttons that ask them; they go once anything is sent.
const props = defineProps<{ turn: ChatTurn, anchor: string, admin?: boolean, suggest?: (question: string) => void }>()

const { t, locale } = useI18n()
const metaLine = (c: RetrievedChunk) => metadataLine({ t, locale: locale.value }, c.metadata)

// The answer as text, citation markers ([2] or grouped [1, 3]) and Image markers (ADR 0007). Each
// number in a citation marker links to its source once the citations are known. An Image marker
// always arrives whole inside one delta, so splitting the growing answer is safe while streaming.
const marker = /(\[\d+(?:\s*,\s*\d+)*\])/
const parts = computed(() => splitImages(props.turn.answer).flatMap<{ text?: string, image?: string, refs?: { n: string, cited: boolean }[] }>(p => p.text === undefined
  ? [p]
  : p.text.split(marker).filter(Boolean).map(text => ({
      text,
      refs: marker.test(text)
        ? text.match(/\d+/g)!.map(n => ({ n, cited: props.turn.citations.some(c => String(c.n) === n) }))
        : undefined,
    }))))

// A Chunk can hold many Images: show the first few thumbnails, the rest on request.
const THUMBS = 6
const expanded = ref(new Set<number>())
function toggle(n: number) {
  if (!expanded.value.delete(n)) expanded.value.add(n)
}
</script>

<template>
  <div class="max-w-[80%] self-end whitespace-pre-wrap rounded-md bg-clarity-50 px-3.5 py-2.5 text-clarity-900">{{ turn.question }}</div>

  <UAlert
    v-if="turn.state === 'failed'"
    color="error"
    variant="subtle"
    icon="i-lucide-circle-alert"
    :title="t('chat.answer.failed')"
    :description="[turn.failure?.text, turn.failure?.requestId && t('errors.requestId', { id: turn.failure.requestId })].filter(Boolean).join(' ')"
    role="alert"
  />

  <div v-else class="flex max-w-[760px] gap-3">
    <span class="flex size-8 flex-none items-center justify-center rounded-full bg-nav text-toned" aria-hidden="true">
      <UIcon name="i-lucide-bot" class="size-[18px]" />
    </span>
    <div class="flex min-w-0 flex-1 flex-col gap-3">
      <p v-if="turn.state === 'streaming' && !turn.answer" class="flex items-center gap-2 text-muted">
        <UIcon name="i-lucide-loader-circle" class="size-4 animate-spin motion-reduce:animate-none" />
        {{ t('chat.answer.searching') }}
      </p>
      <div v-else class="whitespace-pre-wrap break-words">
        <template v-for="(p, j) in parts" :key="j">
          <ContentImage v-if="p.image" :id="p.image" :alt="t('images.inAnswer')" class="my-1 h-[120px] min-w-[120px] p-3 align-top" />
          <span v-else-if="p.refs" class="text-xs font-semibold">[<template v-for="(r, k) in p.refs" :key="k"><template v-if="k">, </template><a v-if="r.cited" :href="`#${anchor}-${r.n}`" class="link">{{ r.n }}</a><template v-else>{{ r.n }}</template></template>]</span>
          <template v-else>{{ p.text }}</template>
        </template>
        <span v-if="turn.state === 'streaming'" class="ms-0.5 inline-block h-4 w-1.5 animate-pulse bg-primary align-middle motion-reduce:animate-none" aria-hidden="true" />
      </div>

      <div v-if="turn.state === 'interrupted' || turn.noContext" class="flex flex-wrap items-center gap-2">
        <UBadge v-if="turn.state === 'interrupted'" color="warning" variant="subtle">{{ t('chat.answer.interrupted') }}</UBadge>
        <UBadge v-if="turn.noContext" color="error" variant="subtle">{{ t('chat.answer.noContext') }}</UBadge>
        <span v-if="turn.failure" class="text-xs text-failure">
          {{ turn.failure.text }}
          <template v-if="turn.failure.requestId">{{ t('errors.requestId', { id: turn.failure.requestId }) }}</template>
        </span>
        <span v-else-if="turn.noContext" class="text-xs text-muted">{{ t('chat.answer.noContextHint') }}</span>
      </div>

      <div v-if="turn.citations.length" class="rounded-md border border-default">
        <div class="border-b border-default bg-default px-3 py-1.5 text-xs font-semibold text-toned">{{ t('chat.answer.sources') }}</div>
        <div
          v-for="c in turn.citations"
          :id="`${anchor}-${c.n}`"
          :key="c.n"
          class="flex gap-2.5 border-b border-default px-3 py-2 text-[13px] last:border-b-0"
        >
          <span class="font-semibold text-primary">{{ c.n }}</span>
          <div class="min-w-0 flex-1">
            <ULink v-if="admin" :to="`/documents/${c.document_id}`" raw class="font-medium">{{ c.document_title }}</ULink>
            <span v-else class="font-medium">{{ c.document_title }}</span>
            <div class="line-clamp-2 text-xs text-muted"><ContentChunkText :text="c.text" /></div>
            <div v-if="c.metadata?.length" class="text-xs text-toned">{{ metaLine(c) }}</div>
            <ChatAlsoIn :chunk="c" :admin />
            <div v-if="c.image_ids.length" :id="`${anchor}-${c.n}-images`" class="mt-1.5 flex flex-wrap gap-1.5">
              <ContentImage v-for="id in expanded.has(c.n) ? c.image_ids : c.image_ids.slice(0, THUMBS)" :id :key="id" :alt="t('images.inSource', { title: c.document_title })" class="size-12 p-1" />
              <UButton
                v-if="c.image_ids.length > THUMBS"
                color="neutral"
                variant="outline"
                :aria-expanded="expanded.has(c.n)"
                :aria-controls="`${anchor}-${c.n}-images`"
                :aria-label="expanded.has(c.n) ? t('images.less') : t('images.more', { n: c.image_ids.length - THUMBS })"
                :icon="expanded.has(c.n) ? 'i-lucide-chevron-up' : undefined"
                class="size-12 justify-center tabular-nums normal-case tracking-normal"
                @click="toggle(c.n)"
              >
                <template v-if="!expanded.has(c.n)">+{{ c.image_ids.length - THUMBS }}</template>
              </UButton>
            </div>
          </div>
          <span v-if="admin" class="text-xs tabular-nums text-toned">{{ c.score.toFixed(2) }}</span>
        </div>
      </div>

      <slot />

      <div v-if="suggest && turn.state === 'done' && turn.suggestions?.length" role="group" :aria-label="t('chat.answer.suggestions')" class="flex flex-wrap gap-2">
        <UButton v-for="(q, k) in turn.suggestions" :key="k" variant="suggestion" @click="suggest(q)">{{ q }}</UButton>
      </div>
    </div>
  </div>
</template>
