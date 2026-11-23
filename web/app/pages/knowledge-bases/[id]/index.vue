<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'

// Documents tab: the Knowledge Base's Documents, oldest first, one cursor page at a time.
const props = defineProps<{ knowledgeBase: KnowledgeBase }>()

const { t } = useI18n()
const api = useApi()
const showError = useApiErrors()
const when = useWhen()

type Status = KbDocument['status']
const filter = ref<Status | 'all'>('all')
const statusItems = computed(() => [
  { value: 'all', label: t('documents.allStatuses') },
  ...(Object.keys(documentStatusBadge) as Status[]).map(value => ({ value, label: t(`documents.status.${value}`) })),
])

const docs = ref<KbDocument[]>([])
const nextCursor = ref<string>()
const loadFailed = ref(false)
async function load(cursor?: string) {
  const status = filter.value === 'all' ? undefined : filter.value
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/knowledge-bases/{id}/documents', {
      params: { path: { id: props.knowledgeBase.id }, query: { status, cursor } },
    })
    if ((filter.value === 'all' ? undefined : filter.value) !== status) return // the filter changed meanwhile
    if (data) {
      docs.value = cursor ? [...docs.value, ...data.items] : data.items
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
watch(filter, () => load())

// Statuses update in place while anything listed is still on its way to ready or failed.
// ponytail: one GET per pending Document; re-list the loaded pages instead if bulk uploads make that many requests.
const pending = (d: KbDocument) => d.status === 'queued' || d.status === 'indexing'
usePoll(() => docs.value.some(pending), async () => {
  const fresh = await Promise.all(docs.value.filter(pending).map(d => api.GET('/api/documents/{id}', { params: { path: { id: d.id } } })))
  for (const { data } of fresh) {
    if (data) docs.value = docs.value.map(d => (d.id === data.id ? data : d))
  }
})

const columns = computed<TableColumn<KbDocument>[]>(() => [
  { accessorKey: 'title', header: t('documents.fields.title') },
  { accessorKey: 'status', header: t('documents.fields.status') },
  { accessorKey: 'chunk_count', header: () => h('span', { class: 'block text-right' }, t('documents.fields.chunks')), meta: { class: { td: 'text-right tabular-nums' } } },
  { accessorKey: 'updated_at', header: t('documents.fields.updated') },
])

const adding = ref(false)
const uploader = useTemplateRef('uploader')
function added(d: KbDocument) {
  // The list is oldest first: a new Document belongs on screen only once the last page is loaded.
  if (!nextCursor.value && (filter.value === 'all' || filter.value === d.status)) docs.value.push(d)
}
</script>

<template>
  <div>
    <div class="mt-5 flex flex-wrap items-center gap-3">
      <UButton icon="i-lucide-upload" @click="uploader?.pick()">{{ t('documents.upload.pick') }}</UButton>
      <UButton variant="outline" @click="adding = true">{{ t('documents.addText') }}</UButton>
      <USelect v-model="filter" :items="statusItems" :aria-label="t('documents.fields.status')" class="ms-auto w-56" />
    </div>

    <DocumentsUpload ref="uploader" :knowledge-base-id="knowledgeBase.id" @added="added" />

    <UAlert
      v-if="loadFailed"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t('documents.loadFailed')"
      :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: () => load() }]"
      class="mt-4"
      role="alert"
    />
    <div v-else class="mt-4 min-w-0 overflow-hidden rounded-md border border-default bg-card">
      <UTable
        :data="docs"
        :columns="columns"
        :ui="{ th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-2.5 text-[13px] text-default' }"
      >
        <template #empty>
          <div class="flex flex-col items-center gap-3 py-6">
            <span class="text-muted">{{ filter === 'all' ? t('documents.empty') : t('documents.emptyFiltered') }}</span>
            <UButton v-if="filter === 'all'" icon="i-lucide-upload" @click="uploader?.pick()">{{ t('documents.upload.pick') }}</UButton>
          </div>
        </template>
        <template #title-cell="{ row }">
          <ULink :to="`/documents/${row.original.id}`" raw class="link font-medium">{{ row.original.title }}</ULink>
          <div v-if="row.original.status === 'failed' && row.original.error" class="whitespace-normal text-[11px] text-failure">{{ row.original.error }}</div>
        </template>
        <template #status-cell="{ row }">
          <DocumentsStatusBadge :status="row.original.status" />
        </template>
        <template #chunk_count-cell="{ row }">
          <span v-if="row.original.status === 'ready'">{{ row.original.chunk_count }}</span>
          <span v-else class="text-muted">—</span>
        </template>
        <template #updated_at-cell="{ row }">
          <span class="text-muted">{{ when(row.original.updated_at) }}</span>
        </template>
      </UTable>
      <div class="flex flex-wrap items-center gap-4 border-t border-default bg-default px-3 py-2 text-xs text-toned">
        <UButton v-if="nextCursor" variant="ghost" loading-auto @click="load(nextCursor)">{{ t('common.loadMore') }}</UButton>
        <span class="ms-auto">{{ t('documents.shown', { n: docs.length }) }}</span>
      </div>
    </div>

    <DocumentsTextForm v-if="adding" v-model:open="adding" :knowledge-base-id="knowledgeBase.id" @added="added" />
  </div>
</template>
