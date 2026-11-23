<script setup lang="ts">
// One question and its answer (Main and Chat mockups): the question bubble, then the answer with its
// [n] markers linked to the numbered sources. The default slot sits under the answer (Feedback).
// `anchor` keeps the source ids unique on the page. `admin` adds what only Admins see (uiux skill,
// Transparency for Admins): sources link to their Document and show their score.
const props = defineProps<{ turn: ChatTurn, anchor: string, admin?: boolean }>()

const { t } = useI18n()

// The answer as text and citation markers, [2] or grouped [1, 3]. Each number in a marker links
// to its source once the citations are known.
const marker = /(\[\d+(?:\s*,\s*\d+)*\])/
const parts = computed(() => props.turn.answer.split(marker).filter(Boolean).map(text => ({
  text,
  refs: marker.test(text)
    ? text.match(/\d+/g)!.map(n => ({ n, cited: props.turn.citations.some(c => String(c.n) === n) }))
    : undefined,
})))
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
      <p v-else class="whitespace-pre-wrap break-words">
        <template v-for="(p, j) in parts" :key="j">
          <span v-if="p.refs" class="text-xs font-semibold">[<template v-for="(r, k) in p.refs" :key="k"><template v-if="k">, </template><a v-if="r.cited" :href="`#${anchor}-${r.n}`" class="link">{{ r.n }}</a><template v-else>{{ r.n }}</template></template>]</span>
          <template v-else>{{ p.text }}</template>
        </template>
        <span v-if="turn.state === 'streaming'" class="ms-0.5 inline-block h-4 w-1.5 animate-pulse bg-primary align-middle motion-reduce:animate-none" aria-hidden="true" />
      </p>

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
            <div class="line-clamp-2 text-xs text-muted">{{ c.text }}</div>
          </div>
          <span v-if="admin" class="text-xs tabular-nums text-toned">{{ c.score.toFixed(2) }}</span>
        </div>
      </div>

      <slot />
    </div>
  </div>
</template>
