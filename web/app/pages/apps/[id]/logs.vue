<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'

// Logs tab (AppLogs mockup): every User's Conversations with the App, newest first, one cursor page
// at a time; the chosen one (?c=id) opens on the right with each answer's Chunks, tokens and time.
// Preview Conversations never reach this list (the server leaves them out).
const props = defineProps<{ app: App }>()

const { t, locale } = useI18n()
const api = useApi()
const route = useRoute()
const showError = useApiErrors()
const when = useWhen()
const num = (v: number) => v.toLocaleString(locale.value)
const list = computed(() => new Intl.ListFormat(locale.value, { type: 'unit', style: 'short' }))
const seconds = (ms: number) => (ms / 1000).toLocaleString(locale.value, { minimumFractionDigits: 1, maximumFractionDigits: 1 })

const fieldsOf = useMetadataFields(() => props.app.knowledge_base_ids)
const fields = computed(() => fieldsOf())

const logs = ref<LogConversationSummary[]>([])
const nextCursor = ref<string>()
const loadFailed = ref(false)
async function load(cursor?: string) {
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/apps/{id}/logs', { params: { path: { id: props.app.id }, query: { cursor } } })
    if (data) {
      logs.value = cursor ? [...logs.value, ...data.items] : data.items
      nextCursor.value = data.next_cursor
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  if (!cursor) loadFailed.value = true
}
await load()

const columns = computed<TableColumn<LogConversationSummary>[]>(() => {
  const right = (key: string) => () => h('span', { class: 'block text-right' }, t(key))
  const numeric = { class: { td: 'text-right tabular-nums' } }
  return [
    { accessorKey: 'created_at', header: t('apps.logs.fields.time') },
    { id: 'who', header: t('apps.logs.fields.who') },
    { accessorKey: 'first_question', header: t('apps.logs.fields.question') },
    { accessorKey: 'categories', header: t('apps.logs.fields.category') },
    { id: 'flags', header: t('apps.logs.fields.flags') },
    { id: 'feedback', header: t('apps.logs.fields.feedback') },
    { accessorKey: 'total_tokens', header: right('apps.logs.fields.tokens'), meta: numeric },
    { accessorKey: 'latency_ms', header: right('apps.logs.fields.latency'), meta: numeric },
  ]
})

// The open Conversation.
const selectedId = computed(() => (route.query.c as string) || undefined)
const detail = ref<LogConversation>()
const turns = ref<ChatTurn[]>([])
const detailFailure = ref<'not_found' | 'failed'>()
async function loadDetail(id: string) {
  detailFailure.value = undefined
  try {
    const { data, error, response } = await api.GET('/api/logs/{id}', { params: { path: { id } } })
    if (selectedId.value !== id) return // another row was chosen meanwhile
    if (data && data.app_id === props.app.id) {
      detail.value = data
      turns.value = messagesToTurns(data.messages)
      return
    }
    if (data || response.status === 404) {
      detailFailure.value = 'not_found'
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  detailFailure.value = 'failed'
}
watch(selectedId, (id) => {
  detail.value = undefined
  turns.value = []
  if (id) loadDetail(id)
}, { immediate: true })
</script>

<template>
  <div class="mt-6 flex flex-wrap items-start gap-6">
    <div class="flex min-w-0 flex-[999_1_640px] flex-col gap-6">
      <UAlert
        v-if="loadFailed"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :description="t('apps.logs.loadFailed')"
        :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: () => load() }]"
        role="alert"
      />
      <UEmpty
        v-else-if="!logs.length"
        variant="outline"
        icon="i-lucide-scroll-text"
        :title="t('apps.logs.empty.title')"
        :description="t('apps.logs.empty.description')"
        :actions="[{ label: t('apps.tabs.settings'), color: 'neutral', variant: 'outline', to: `/apps/${app.id}` }]"
      />
      <div v-else class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
        <UTable
          :data="logs"
          :columns="columns"
          :meta="{ class: { tr: row => (row.original.id === selectedId ? 'bg-clarity-50/40' : '') } }"
          :ui="{ th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-2.5 text-[13px] text-default align-top', tr: 'data-[selectable=true]:cursor-pointer' }"
          @select="(_, row) => navigateTo({ query: { c: row.original.id } }, { replace: true })"
        >
          <template #created_at-cell="{ row }">
            <span class="text-muted">{{ when(row.original.created_at) }}</span>
          </template>
          <template #who-cell="{ row }">
            <span class="flex flex-wrap items-center gap-1.5">
              {{ row.original.user_email ?? row.original.end_user }}
              <UBadge v-if="row.original.end_user !== null" color="neutral" variant="outline" size="sm" :title="t('apps.logs.endUser')">{{ t('apps.logs.endUserBadge') }}</UBadge>
            </span>
          </template>
          <template #first_question-cell="{ row }">
            <ULink :to="{ query: { c: row.original.id } }" replace raw class="link line-clamp-2 block min-w-40 max-w-[320px] whitespace-normal">{{ row.original.first_question }}</ULink>
            <div class="text-[11px] text-muted">{{ t('apps.logs.messages', { n: row.original.message_count }) }}</div>
          </template>
          <template #categories-cell="{ row }">
            <span v-if="row.original.categories.length" class="block min-w-28 whitespace-normal">{{ list.format(row.original.categories) }}</span>
            <span v-else class="text-muted">—</span>
          </template>
          <template #flags-cell="{ row }">
            <div class="flex flex-wrap gap-1.5">
              <UBadge v-if="row.original.no_context" color="error" variant="subtle">{{ t('chat.answer.noContext') }}</UBadge>
              <UBadge v-if="row.original.no_category" color="neutral" variant="subtle">{{ t('chat.answer.noCategory') }}</UBadge>
              <UBadge v-if="row.original.retried_without_filters" color="warning" variant="subtle">{{ t('apps.logs.retried') }}</UBadge>
            </div>
          </template>
          <template #feedback-cell="{ row }">
            <div v-if="row.original.feedback_up || row.original.feedback_down" class="flex gap-3 tabular-nums">
              <span v-if="row.original.feedback_up" class="flex items-center gap-1 text-ok-text" :aria-label="t('apps.logs.feedbackUp', { n: row.original.feedback_up })">
                <UIcon name="i-lucide-thumbs-up" class="size-4" />{{ row.original.feedback_up }}
              </span>
              <span v-if="row.original.feedback_down" class="flex items-center gap-1 text-bad-text" :aria-label="t('apps.logs.feedbackDown', { n: row.original.feedback_down })">
                <UIcon name="i-lucide-thumbs-down" class="size-4" />{{ row.original.feedback_down }}
              </span>
            </div>
            <span v-else class="text-muted">—</span>
          </template>
          <template #latency_ms-cell="{ row }">
            <template v-if="row.original.latency_ms !== null">{{ t('apps.logs.latency', { s: seconds(row.original.latency_ms) }) }}</template>
            <span v-else class="text-muted">—</span>
          </template>
          <template #total_tokens-cell="{ row }">
            <template v-if="row.original.total_tokens">{{ num(row.original.total_tokens) }}</template>
            <span v-else class="text-muted">—</span>
          </template>
        </UTable>
        <div class="flex flex-wrap items-center gap-4 border-t border-default bg-default px-3 py-2 text-xs text-toned">
          <UButton v-if="nextCursor" variant="ghost" loading-auto @click="load(nextCursor)">{{ t('common.loadMore') }}</UButton>
          <span class="ms-auto">{{ t('apps.logs.shown', { n: logs.length }) }}</span>
        </div>
      </div>
    </div>

    <section
      v-if="logs.length || selectedId"
      :aria-label="t('apps.logs.detailLabel')"
      class="min-w-0 flex-[1_1_380px] rounded-md border border-default bg-card shadow-card"
    >
      <p v-if="!selectedId" class="p-5 text-[13px] text-muted">{{ t('apps.logs.select') }}</p>
      <UAlert
        v-else-if="detailFailure"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :description="t(detailFailure === 'not_found' ? 'apps.logs.notFound' : 'apps.logs.detailFailed')"
        :actions="detailFailure === 'failed' ? [{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: () => loadDetail(selectedId!) }] : []"
        class="m-5"
        role="alert"
      />
      <p v-else-if="!detail" class="flex items-center gap-2 p-5 text-muted">
        <UIcon name="i-lucide-loader-circle" class="size-4 animate-spin motion-reduce:animate-none" />
      </p>
      <template v-else>
        <div class="flex min-h-13 flex-wrap items-center gap-x-3 border-b border-default py-1 ps-5 pe-3">
          <h2 class="text-base font-medium text-highlighted">{{ t('apps.logs.detailTitle', { when: when(detail.created_at) }) }}</h2>
          <span class="flex items-center gap-1.5 text-xs text-muted">
            {{ detail.user_email ?? detail.end_user }}
            <UBadge v-if="detail.end_user !== null" color="neutral" variant="outline" size="sm" :title="t('apps.logs.endUser')">{{ t('apps.logs.endUserBadge') }}</UBadge>
          </span>
          <UButton
            :to="{ query: {} }"
            replace
            icon="i-lucide-x"
            color="neutral"
            variant="ghost"
            class="ms-auto size-11 px-0"
            :aria-label="t('apps.logs.close')"
          />
        </div>
        <div class="flex flex-col gap-4 p-5">
          <template v-for="(turn, i) in turns" :key="i">
            <ChatAnswer :turn="turn" :anchor="`log-${i}`" admin>
              <div v-if="turn.messageId" class="flex items-center gap-2 text-xs text-toned">
                {{ t('apps.logs.feedback') }}
                <UBadge v-if="turn.feedback === 'up'" color="success" variant="subtle" icon="i-lucide-thumbs-up">{{ t('chat.feedback.up') }}</UBadge>
                <UBadge v-else-if="turn.feedback === 'down'" color="error" variant="subtle" icon="i-lucide-thumbs-down">{{ t('chat.feedback.down') }}</UBadge>
                <span v-else class="text-muted">{{ t('apps.logs.noFeedback') }}</span>
              </div>
            </ChatAnswer>
            <ChatTrace v-if="turn.messageId" :turn="turn" open :categorized="app.categories.length > 0" :fields />
          </template>
        </div>
      </template>
    </section>
  </div>
</template>
