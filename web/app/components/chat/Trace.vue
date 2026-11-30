<script setup lang="ts">
// How an answer was produced (uiux skill, Transparency for Admins): the Category and Standalone
// Question, the Metadata filters (static from the Category, extracted by the LLM, passed by an API caller) and a retry without
// the extracted ones, every retrieved Chunk with its score, the Suggested Questions (when that step ran),
// tokens and timing. Preview and logs only.
// `categorized`: the App has Categories. Without them Classification runs only to rewrite a
// follow-up, so "no Category" would mean nothing and the row is left out.
// `fields`: the App's Metadata Fields, to name filter fields and options by label.
const props = defineProps<{ turn: ChatTurn, open?: boolean, categorized: boolean, fields: MetadataField[] }>()

const { t, locale } = useI18n()
const num = (v: number) => v.toLocaleString(locale.value)
const condition = (c: MetadataCondition) => conditionText({ t, locale: locale.value }, c, props.fields)
const cls = computed(() => props.turn.trace?.classification ?? null)
const showCategory = computed(() => !!cls.value && (props.categorized || !!cls.value.category || cls.value.fixed_reply))
// The App's no-Category reply was sent: no search and no answer call.
const fixedReply = computed(() => !!cls.value?.fixed_reply)
const sq = computed(() => props.turn.trace?.suggestions ?? null)
const total = computed(() => {
  const tr = props.turn.trace
  return tr ? (cls.value?.classification_ms ?? 0) + tr.retrieval_ms + tr.generation_ms + (sq.value?.suggestions_ms ?? 0) : 0
})
</script>

<template>
  <details :open="open" class="@container rounded-md border border-default">
    <summary class="cursor-pointer bg-default px-3.5 py-2.5 text-[13px] font-semibold">{{ t('chat.answer.trace') }}</summary>
    <dl class="grid grid-cols-[minmax(0,120px)_minmax(0,1fr)] text-[13px] @lg:grid-cols-[170px_minmax(0,1fr)]">
      <template v-if="cls">
        <template v-if="showCategory">
          <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.category') }}</dt>
          <dd class="min-w-0 border-t border-default px-3.5 py-2">
            <template v-if="cls.category">{{ cls.category }}</template>
            <span v-else class="text-muted">{{ t('chat.answer.noCategory') }}</span>
            <div v-if="fixedReply" class="text-xs text-muted">{{ t('chat.answer.noCategoryReply') }}</div>
          </dd>
        </template>
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.standaloneQuestion') }}</dt>
        <dd class="min-w-0 border-t border-default px-3.5 py-2 break-words">
          {{ cls.standalone_question }}
          <template v-if="cls.failed">
            <UBadge color="error" variant="subtle" class="ms-2">{{ t('chat.answer.classificationFailed') }}</UBadge>
            <div v-if="cls.error" class="text-xs text-failure">{{ cls.error }}</div>
          </template>
        </dd>
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.filters') }}</dt>
        <dd class="min-w-0 border-t border-default px-3.5 py-2">
          <span v-if="!cls.static_filter.length && !cls.filters.length" class="text-muted">{{ t('chat.answer.noFilters') }}</span>
          <div v-else class="flex flex-wrap gap-1.5">
            <UBadge v-for="(c, i) in cls.static_filter" :key="`s${i}`" color="neutral" variant="subtle" class="h-auto min-h-[22px] py-0.5 whitespace-normal">{{ condition(c) }} · {{ t('chat.answer.fromCategory') }}</UBadge>
            <UBadge v-for="(c, i) in cls.filters" :key="`x${i}`" color="info" variant="subtle" class="h-auto min-h-[22px] py-0.5 whitespace-normal">{{ condition(c) }} · {{ t('chat.answer.fromLlm') }}</UBadge>
          </div>
        </dd>
      </template>
      <!-- The API caller's own filters (public Chat API), ANDed in whether or not Classification ran. -->
      <template v-if="turn.trace?.api_filters.length">
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.apiFilters') }}</dt>
        <dd class="min-w-0 border-t border-default px-3.5 py-2">
          <div class="flex flex-wrap gap-1.5">
            <UBadge v-for="(c, i) in turn.trace.api_filters" :key="`a${i}`" color="neutral" variant="subtle" class="h-auto min-h-[22px] py-0.5 whitespace-normal">{{ condition(c) }}</UBadge>
          </div>
        </dd>
      </template>
      <template v-if="cls">
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.retry') }}</dt>
        <dd class="min-w-0 border-t border-default px-3.5 py-2">
          <template v-if="cls.retried_without_filters">
            <UBadge color="warning" variant="subtle">{{ t('chat.answer.retried') }}</UBadge>
            <div class="mt-1 text-xs text-muted">{{ t('chat.answer.retriedHint') }}</div>
          </template>
          <span v-else class="text-muted">{{ t('chat.answer.retryNotNeeded') }}</span>
        </dd>
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.classificationTokens') }}</dt>
        <dd class="border-t border-default px-3.5 py-2 tabular-nums">
          <template v-if="cls.usage">{{ t('chat.answer.usage', { prompt: num(cls.usage.prompt_tokens), completion: num(cls.usage.completion_tokens), total: num(cls.usage.total_tokens) }) }}</template>
          <span v-else class="text-muted">{{ t('chat.answer.noUsage') }}</span>
        </dd>
      </template>
      <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.chunks') }}</dt>
      <dd class="min-w-0 border-t border-default px-3.5 py-2">
        <span v-if="!turn.trace?.chunks.length" class="text-muted">{{ t('chat.answer.noChunks') }}</span>
        <ol v-else class="flex flex-col gap-2">
          <li v-for="c in turn.trace.chunks" :key="c.chunk_id" class="flex gap-2.5">
            <span class="font-semibold text-primary">{{ c.n }}</span>
            <div class="min-w-0 flex-1">
              <div class="font-medium">{{ c.document_title }}</div>
              <div class="line-clamp-2 text-xs text-muted"><ContentChunkText :text="c.text" /></div>
              <ChatAlsoIn :chunk="c" />
            </div>
            <span class="text-xs tabular-nums text-toned">{{ c.score.toFixed(2) }}</span>
          </li>
        </ol>
      </dd>
      <!-- What the chat Model got as its system message; null when no chat call was made, and in logs. -->
      <template v-if="turn.trace?.system_message">
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.systemMessage') }}</dt>
        <dd class="min-w-0 border-t border-default px-3.5 py-2">
          <details>
            <summary class="cursor-pointer text-primary">{{ t('chat.answer.systemMessageShow', { n: num(turn.trace.system_message.length) }) }}</summary>
            <pre class="mt-1.5 max-h-96 overflow-auto font-mono text-xs whitespace-pre-wrap break-words">{{ turn.trace.system_message }}</pre>
          </details>
        </dd>
      </template>
      <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.tokens') }}</dt>
      <dd class="border-t border-default px-3.5 py-2 tabular-nums">
        <template v-if="turn.usage">{{ t('chat.answer.usage', { prompt: num(turn.usage.prompt_tokens), completion: num(turn.usage.completion_tokens), total: num(turn.usage.total_tokens) }) }}</template>
        <span v-else class="text-muted">{{ t(turn.noContext || fixedReply ? 'chat.answer.noChatCall' : 'chat.answer.noUsage') }}</span>
      </dd>
      <template v-if="sq">
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.suggestions') }}</dt>
        <dd class="min-w-0 border-t border-default px-3.5 py-2 break-words">
          <ul v-if="sq.questions.length" class="flex flex-col gap-1">
            <li v-for="(q, i) in sq.questions" :key="i">{{ q }}</li>
          </ul>
          <template v-else-if="sq.failed">
            <UBadge color="error" variant="subtle">{{ t('chat.answer.suggestionsFailed') }}</UBadge>
            <div v-if="sq.error" class="text-xs text-failure">{{ sq.error }}</div>
          </template>
          <span v-else class="text-muted">{{ t('chat.answer.noSuggestions') }}</span>
        </dd>
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.suggestionsTokens') }}</dt>
        <dd class="border-t border-default px-3.5 py-2 tabular-nums">
          <template v-if="sq.usage">{{ t('chat.answer.usage', { prompt: num(sq.usage.prompt_tokens), completion: num(sq.usage.completion_tokens), total: num(sq.usage.total_tokens) }) }}</template>
          <span v-else class="text-muted">{{ t('chat.answer.noUsage') }}</span>
        </dd>
      </template>
      <template v-if="turn.trace">
        <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('chat.answer.timing') }}</dt>
        <dd class="border-t border-default px-3.5 py-2 tabular-nums">
          <template v-if="cls">{{ t('chat.answer.classificationMs', { ms: num(cls.classification_ms) }) }} · </template>
          {{ t('chat.answer.timingValue', { retrieval: num(turn.trace.retrieval_ms), generation: num(turn.trace.generation_ms) }) }}
          <template v-if="sq"> · {{ t('chat.answer.suggestionsMs', { ms: num(sq.suggestions_ms) }) }}</template>
          · {{ t('chat.answer.totalMs', { ms: num(total) }) }}
        </dd>
      </template>
    </dl>
  </details>
</template>
