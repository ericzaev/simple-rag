<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'

// Documents tab: the Knowledge Base's Documents, oldest first, one cursor page at a time, filtered by
// status, Metadata and System Fields; selected rows can get one field's value at once.
const props = defineProps<{ knowledgeBase: KnowledgeBase }>()

const i18n = useI18n()
const { t } = i18n
const api = useApi()
const showError = useApiErrors()
const when = useWhen()
const kbId = props.knowledgeBase.id

type Status = KbDocument['status']
const filter = ref<Status | 'all'>('all')
const statusItems = computed(() => [
  { value: 'all', label: t('documents.allStatuses') },
  ...(Object.keys(documentStatusBadge) as Status[]).map(value => ({ value, label: t(`documents.status.${value}`) })),
])
const conditions = ref<FilterCondition[]>([])
// The search box (`q`: title, filename and text Metadata), applied 300 ms after the last keystroke.
const search = ref('')
const q = ref('')
let searchTimer: ReturnType<typeof setTimeout> | undefined
watch(search, (v) => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => (q.value = v.trim()), 300)
})
onScopeDispose(() => clearTimeout(searchTimer))
const filtered = computed(() => filter.value !== 'all' || conditions.value.length > 0 || q.value !== '')
// Date filters on created_at/updated_at compare calendar days in this zone, the one the dates are shown in.
const tz = Intl.DateTimeFormat().resolvedOptions().timeZone
const query = () => ({
  q: q.value || undefined,
  tz,
  status: filter.value === 'all' ? undefined : filter.value,
  filter: conditions.value.length ? conditions.value.map(filterParam) : undefined,
})

// The schema gives the Metadata columns, filters and forms; the page works without it.
const fields = ref<MetadataField[]>([])
async function loadFields() {
  const { data } = await api.GET('/api/knowledge-bases/{id}/metadata-fields', { params: { path: { id: kbId } } }).catch(() => ({ data: undefined }))
  if (data) fields.value = data.items
}

// Whether any Document waits for required Metadata: one GET of one item, as the list has no counts.
const waiting = ref(false)
async function checkWaiting() {
  const { data } = await api.GET('/api/knowledge-bases/{id}/documents', { params: { path: { id: kbId }, query: { status: 'needs_metadata', limit: 1 } } }).catch(() => ({ data: undefined }))
  if (data) waiting.value = data.items.length > 0
}

const docs = ref<KbDocument[]>([])
const nextCursor = ref<string>()
const loadFailed = ref(false)
async function load(cursor?: string) {
  const q = query()
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/knowledge-bases/{id}/documents', {
      params: { path: { id: kbId }, query: { ...q, cursor } },
    })
    if (JSON.stringify(query()) !== JSON.stringify(q)) return // the filters changed meanwhile
    if (data) {
      docs.value = cursor ? [...docs.value, ...data.items] : data.items
      nextCursor.value = data.next_cursor
      if (!cursor) checkWaiting() // every reload re-asks, so the banner never outlives the last waiting Document
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  if (!cursor) loadFailed.value = true
}
await Promise.all([load(), loadFields()])

// Statuses update in place while anything listed is still on its way to ready, failed or needs_metadata.
// ponytail: one GET per pending Document; re-list the loaded pages instead if bulk uploads make that many requests.
const pending = (d: KbDocument) => inProgress(d.status)
usePoll(() => docs.value.some(pending), async () => {
  const fresh = await Promise.all(docs.value.filter(pending).map(d => api.GET('/api/documents/{id}', { params: { path: { id: d.id } } })))
  let changed = false
  for (const { data } of fresh) {
    if (!data) continue
    const was = docs.value.find(d => d.id === data.id)?.status
    changed ||= (was === 'needs_metadata') !== (data.status === 'needs_metadata')
    docs.value = docs.value.map(d => (d.id === data.id ? data : d))
  }
  // A Document entering or leaving needs_metadata: ask the server, which sees beyond the loaded page.
  if (changed) await checkWaiting()
})

const fmt = (f: MetadataField, d: KbDocument) =>
  f.key in d.metadata ? formatMetadata({ t, locale: i18n.locale.value }, f.type, d.metadata[f.key], f.options) : '—'
const columns = computed<TableColumn<KbDocument>[]>(() => [
  { id: 'select' },
  { accessorKey: 'title', header: t('documents.fields.title') },
  { accessorKey: 'status', header: t('documents.fields.status') },
  ...fields.value.map<TableColumn<KbDocument>>(f => ({
    id: `m_${f.key}`,
    header: f.label,
    cell: ({ row }) => fmt(f, row.original),
    meta: f.type === 'number' ? { class: { th: 'text-right', td: 'text-right tabular-nums' } } : undefined,
  })),
  { accessorKey: 'chunk_count', header: () => h('span', { class: 'block text-right' }, t('documents.fields.chunks')), meta: { class: { td: 'text-right tabular-nums' } } },
  { accessorKey: 'updated_at', header: t('documents.fields.updated') },
])

// Row selection by Document id, so it survives polling and "show more".
const selection = ref<Record<string, boolean>>({})
const selectedIds = computed(() => Object.keys(selection.value).filter(id => selection.value[id]))
// New filters, new rows: start the selection over.
watch([filter, conditions, q], () => {
  selection.value = {}
  load()
}, { deep: true })
const bulkOpen = ref(false)
function updated(items: KbDocument[]) {
  const byId = new Map(items.map(d => [d.id, d]))
  docs.value = docs.value.map(d => byId.get(d.id) ?? d)
  checkWaiting()
}

const adding = ref(false)
const uploader = useTemplateRef('uploader')
function added(d: KbDocument) {
  if (d.status === 'needs_metadata') waiting.value = true
  // The list is oldest first: a new Document belongs on screen only once the last page is loaded.
  // ponytail: with Metadata filters or a search on, a new Document is left for the next load rather than matched here.
  if (!nextCursor.value && !conditions.value.length && !q.value && (filter.value === 'all' || filter.value === d.status)) docs.value.push(d)
}
</script>

<template>
  <div>
    <UAlert
      v-if="waiting && filter !== 'needs_metadata'"
      color="warning"
      variant="subtle"
      icon="i-lucide-triangle-alert"
      :description="t('documents.waitingMetadata')"
      :actions="[{ label: t('documents.showWaiting'), color: 'warning', variant: 'link', onClick: () => (filter = 'needs_metadata') }]"
      orientation="horizontal"
      class="mt-5"
      role="status"
    />

    <div class="mt-5 flex flex-wrap items-center gap-3">
      <UButton icon="i-lucide-upload" @click="uploader?.pick()">{{ t('documents.upload.pick') }}</UButton>
      <UButton variant="outline" @click="adding = true">{{ t('documents.addText') }}</UButton>
      <UButton v-if="fields.length" variant="outline" :disabled="!selectedIds.length" @click="bulkOpen = true">
        {{ t('documents.bulk.open', { n: selectedIds.length }) }}
      </UButton>
      <div class="ms-auto flex flex-wrap items-center gap-3">
        <UInput
          v-model="search"
          type="search"
          icon="i-lucide-search"
          maxlength="200"
          :placeholder="t('documents.search')"
          :aria-label="t('documents.searchLabel')"
          class="w-64"
        />
        <USelect v-model="filter" :items="statusItems" :aria-label="t('documents.fields.status')" class="w-56" />
        <DocumentsFilter :fields="fields" :disabled="conditions.length >= 20" @add="c => conditions.push(c)" />
      </div>
    </div>
    <ul v-if="conditions.length" :aria-label="t('documents.filter.active')" class="mt-3 flex flex-wrap items-center gap-2">
      <li v-for="(c, i) in conditions" :key="i">
        <UBadge color="neutral" variant="subtle" class="gap-1 pe-0.5">
          {{ c.text }}
          <UButton
            color="neutral"
            variant="link"
            icon="i-lucide-x"
            class="size-5 h-5 px-0"
            :aria-label="t('documents.filter.remove', { text: c.text })"
            @click="conditions.splice(i, 1)"
          />
        </UBadge>
      </li>
      <li><UButton color="neutral" variant="link" class="px-1" @click="conditions = []">{{ t('documents.filter.clear') }}</UButton></li>
    </ul>

    <DocumentsUpload ref="uploader" :knowledge-base="knowledgeBase" :fields="fields" @added="added" />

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
        v-model:row-selection="selection"
        :data="docs"
        :columns="columns"
        :get-row-id="(d: KbDocument) => d.id"
        :ui="{ th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-2.5 text-[13px] text-default' }"
      >
        <template #empty>
          <div class="flex flex-col items-center gap-3 py-6">
            <span class="text-muted">{{ filtered ? t('documents.emptyFiltered') : t('documents.empty') }}</span>
            <UButton v-if="!filtered" icon="i-lucide-upload" @click="uploader?.pick()">{{ t('documents.upload.pick') }}</UButton>
          </div>
        </template>
        <template #select-header="{ table }">
          <UCheckbox
            :model-value="table.getIsSomePageRowsSelected() ? 'indeterminate' : table.getIsAllPageRowsSelected()"
            :aria-label="t('documents.select.all')"
            @update:model-value="v => table.toggleAllPageRowsSelected(!!v)"
          />
        </template>
        <template #select-cell="{ row }">
          <UCheckbox
            :model-value="row.getIsSelected()"
            :aria-label="t('documents.select.one', { title: row.original.title })"
            @update:model-value="v => row.toggleSelected(!!v)"
          />
        </template>
        <template #title-cell="{ row }">
          <ULink :to="`/documents/${row.original.id}`" raw class="link font-medium">{{ row.original.title }}</ULink>
          <div v-if="row.original.status === 'failed' && row.original.error" class="whitespace-normal text-[11px] text-failure">{{ row.original.error }}</div>
        </template>
        <template #status-cell="{ row }">
          <DocumentsStatusBadge :status="row.original.status" />
        </template>
        <template #chunk_count-cell="{ row }">
          <span v-if="row.original.status === 'ready' || row.original.status === 'disabled'">{{ row.original.chunk_count }}</span>
          <span v-else class="text-muted">—</span>
        </template>
        <template #updated_at-cell="{ row }">
          <span class="text-muted">{{ when(row.original.updated_at) }}</span>
        </template>
      </UTable>
      <div class="flex flex-wrap items-center gap-4 border-t border-default bg-default px-3 py-2 text-xs text-toned">
        <span v-if="selectedIds.length">{{ t('documents.select.count', { n: selectedIds.length }) }}</span>
        <UButton v-if="nextCursor" variant="ghost" loading-auto @click="load(nextCursor)">{{ t('common.loadMore') }}</UButton>
        <span class="ms-auto">{{ t('documents.shown', { n: docs.length }) }}</span>
      </div>
    </div>

    <DocumentsTextForm v-if="adding" v-model:open="adding" :knowledge-base-id="knowledgeBase.id" :fields="fields" @added="added" />
    <DocumentsBulkMetadata v-if="bulkOpen" v-model:open="bulkOpen" :knowledge-base-id="knowledgeBase.id" :fields="fields" :docs="docs.filter(d => selection[d.id])" @updated="updated" />
  </div>
</template>
