<script setup lang="ts">
import { z } from 'zod'

// A Document: status, error, its Chunks in text order, its Metadata (a form built from the Knowledge
// Base's schema) and System Fields. Editing and disabling Chunks come later.
definePageMeta({ layout: 'admin' })

const { t, locale } = useI18n()
const api = useApi()
const toast = useToast()
const route = useRoute()
const id = route.params.id as string
const showError = useApiErrors()
const when = useWhen()

const doc = ref<KbDocument>()
const kbName = ref<string>()
const failure = ref<'not_found' | 'failed'>()
async function load() {
  failure.value = undefined
  try {
    const { data, error, response } = await api.GET('/api/documents/{id}', { params: { path: { id } } })
    if (data) {
      doc.value = data
      return
    }
    if (response.status === 404) {
      failure.value = 'not_found'
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  failure.value = 'failed'
}

const chunks = ref<Chunk[]>([])
const nextCursor = ref<number>()
const chunksFailed = ref(false)
async function loadChunks(cursor?: number) {
  chunksFailed.value = false
  try {
    const { data, error } = await api.GET('/api/documents/{id}/chunks', { params: { path: { id }, query: { cursor } } })
    if (data) {
      chunks.value = cursor === undefined ? data.items : [...chunks.value, ...data.items]
      nextCursor.value = data.next_cursor
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  if (cursor === undefined) chunksFailed.value = true
}

// The Metadata form holds the values as edited; save sends only what changed meaning (metadataPatch).
const fields = ref<MetadataField[]>([])
const fieldsFailed = ref(false)
// The form's names are `metadata.<key>`, the server's 422 paths, so the values sit under `metadata`.
const meta = reactive({ metadata: {} as Record<string, unknown> })
const metaSchema = computed(() => z.object({ metadata: metadataSchema(fields.value, t) }))
const metaForm = useTemplateRef('metaForm')
async function loadFields(kbId: string) {
  fieldsFailed.value = false
  const { data } = await api.GET('/api/knowledge-bases/{id}/metadata-fields', { params: { path: { id: kbId } } }).catch(() => ({ data: undefined }))
  if (data) fields.value = data.items
  else fieldsFailed.value = true
}
// Required values the form is about to remove: allowed, but the Document then waits as needs_metadata.
const clearing = computed(() => fields.value.filter(f => f.required && f.key in (doc.value?.metadata ?? {}) && isBlank(meta.metadata[f.key])))
// Required fields without a value: why the Document is needs_metadata.
const missing = computed(() => fields.value.filter(f => f.required && !(f.key in (doc.value?.metadata ?? {}))))

async function saveMeta() {
  const d = doc.value!
  const { data, error } = await api.PATCH('/api/documents/{id}', {
    params: { path: { id } },
    body: { metadata: metadataPatch(fields.value, meta.metadata, d.metadata) },
  })
  if (!data) return showError(error, metaForm.value ?? undefined)
  doc.value = data
  meta.metadata = { ...data.metadata }
  toast.add({ color: 'success', title: t('metadata.saved') })
}

await load()
if (doc.value) {
  meta.metadata = { ...doc.value.metadata }
  await Promise.all([
    loadChunks(),
    loadFields(doc.value.knowledge_base_id),
    // Only for the breadcrumb; the page works without it.
    api.GET('/api/knowledge-bases/{id}', { params: { path: { id: doc.value.knowledge_base_id } } }).then(r => (kbName.value = r.data?.name), () => {}),
  ])
}
// An audio Document's text is its Transcript; its Chunks show it.
const audio = computed(() => isAudio(doc.value?.file_name ?? null))
useHead({ title: () => doc.value?.title ?? t('documents.title') })

// Never shown as done before the server says so: poll until ready, failed or needs_metadata, then read the Chunks.
// Polling replaces only the Document, not the Metadata being edited.
usePoll(() => !!doc.value && inProgress(doc.value.status), async () => {
  const { data } = await api.GET('/api/documents/{id}', { params: { path: { id } } })
  if (!data) return
  const wasReady = doc.value?.status === 'ready'
  doc.value = data
  if (data.status === 'ready' && !wasReady) await loadChunks()
})
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="flex flex-wrap gap-1.5 text-xs text-muted">
      <ULink to="/knowledge-bases" raw class="link">{{ t('knowledgeBases.title') }}</ULink>
      <template v-if="doc">
        <span aria-hidden="true">/</span>
        <ULink :to="`/knowledge-bases/${doc.knowledge_base_id}`" raw class="link">{{ kbName ?? t('documents.knowledgeBase') }}</ULink>
        <span aria-hidden="true">/</span>
        <span>{{ doc.title }}</span>
      </template>
    </nav>

    <UAlert
      v-if="failure"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t(failure === 'not_found' ? 'documents.notFound' : 'documents.loadOneFailed')"
      :actions="failure === 'not_found'
        ? [{ label: t('knowledgeBases.backToList'), color: 'neutral', variant: 'outline', to: '/knowledge-bases' }]
        : [{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
      class="mt-6"
      role="alert"
    />

    <template v-if="doc">
      <div class="mt-2 flex flex-wrap items-center gap-4">
        <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ doc.title }}</h1>
        <DocumentsStatusBadge :status="doc.status" />
        <!-- A plain link: same origin, so the session cookie goes along, and the server sends it as an attachment. -->
        <UButton v-if="doc.file_name" :to="`/api/documents/${doc.id}/file`" external download variant="outline" icon="i-lucide-download" class="ms-auto">
          {{ t('documents.original') }}
        </UButton>
      </div>
      <p class="mt-2 text-[13px] text-muted">
        {{ t('documents.chunkCount', { n: doc.chunk_count }) }}<template v-if="doc.file_size !== null"> · <span class="tabular-nums">{{ formatSize(doc.file_size, locale) }}</span></template>
      </p>

      <UAlert
        v-if="doc.status === 'failed'"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :title="t(audio ? 'documents.failedAudio' : 'documents.failed')"
        :description="doc.error ?? undefined"
        class="mt-5"
        role="alert"
      />
      <UAlert
        v-if="doc.status === 'needs_metadata'"
        color="warning"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :title="t('metadata.needs.title')"
        :description="missing.length ? t('metadata.needs.missing', { fields: missing.map(f => f.label).join(', ') }) : undefined"
        class="mt-5"
        role="status"
      />

      <div class="mt-6 flex flex-wrap items-start gap-6">
        <UCard variant="outline" class="min-w-0 flex-[999_1_600px]">
          <template #header>
            <div>
              <h2 class="text-base font-medium text-highlighted">
                {{ t('chunks.title') }}<template v-if="audio"> · {{ t('documents.transcript') }}</template>
              </h2>
              <p v-if="audio" class="mt-1 text-xs text-muted">{{ t('documents.transcriptHint') }}</p>
            </div>
          </template>
          <UAlert
            v-if="chunksFailed"
            color="error"
            variant="subtle"
            icon="i-lucide-circle-alert"
            :description="t('chunks.loadFailed')"
            :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: () => loadChunks() }]"
            role="alert"
          />
          <p v-else-if="!chunks.length" class="py-4 text-center text-muted">
            {{ inProgress(doc.status) ? t(audio ? 'chunks.pendingAudio' : 'chunks.pending') : doc.status === 'needs_metadata' ? t('chunks.waitingMetadata') : t('chunks.empty') }}
          </p>
          <div v-else class="flex flex-col gap-3">
            <article v-for="c in chunks" :key="c.id" class="rounded-md border border-default bg-card">
              <div class="flex flex-wrap items-center gap-2.5 border-b border-default px-3.5 py-2 text-xs text-toned">
                <span class="font-semibold">{{ t('chunks.n', { n: c.position + 1 }) }}</span>
                <span class="tabular-nums">{{ t('chunks.tokens', { n: c.token_count }) }}</span>
              </div>
              <p class="whitespace-pre-wrap break-words px-3.5 py-3 text-[13px]"><ContentChunkText :text="c.text" images /></p>
            </article>
            <div v-if="nextCursor !== undefined">
              <UButton variant="ghost" loading-auto @click="loadChunks(nextCursor)">{{ t('common.loadMore') }}</UButton>
            </div>
          </div>
        </UCard>

        <div class="flex min-w-0 flex-[1_1_340px] flex-col gap-6">
          <UCard variant="outline">
            <template #header>
              <h2 class="text-base font-medium text-highlighted">{{ t('metadata.title') }}</h2>
            </template>
            <UAlert
              v-if="fieldsFailed"
              color="error"
              variant="subtle"
              icon="i-lucide-circle-alert"
              :description="t('metadata.loadFailed')"
              :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: () => loadFields(doc!.knowledge_base_id) }]"
              role="alert"
            />
            <p v-else-if="!fields.length" class="text-[13px] text-muted">
              {{ t('metadata.noneInKb') }}
              <ULink :to="`/knowledge-bases/${doc.knowledge_base_id}/metadata-fields`" raw class="link">{{ t('metadata.addFields') }}</ULink>
            </p>
            <UForm v-else ref="metaForm" novalidate :schema="metaSchema" :state="meta" class="flex flex-col gap-[18px]" @submit="saveMeta">
              <MetadataFields :fields="fields" :state="meta.metadata" />
              <UAlert
                v-if="clearing.length"
                color="warning"
                variant="subtle"
                icon="i-lucide-triangle-alert"
                :description="t('metadata.removesRequired', { fields: clearing.map(f => f.label).join(', ') })"
                role="status"
              />
              <div>
                <UButton type="submit" loading-auto>{{ t('metadata.save') }}</UButton>
              </div>
            </UForm>
          </UCard>

          <UCard variant="outline" :ui="{ body: 'p-0 sm:p-0' }">
            <template #header>
              <h2 class="text-base font-medium text-highlighted">{{ t('documents.systemFields') }}</h2>
            </template>
            <dl class="grid grid-cols-[130px_minmax(0,1fr)] text-[13px]">
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">title</dt>
              <dd class="min-w-0 break-words border-t border-default px-3.5 py-2">{{ doc.title }}</dd>
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">filename</dt>
              <dd class="min-w-0 break-words border-t border-default px-3.5 py-2">{{ doc.file_name ?? '—' }}</dd>
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">external_id</dt>
              <dd class="min-w-0 break-words border-t border-default px-3.5 py-2">
                <template v-if="doc.external_id">{{ doc.external_id }}</template>
                <span v-else class="text-muted">—</span>
              </dd>
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">created_at</dt>
              <dd class="border-t border-default px-3.5 py-2">{{ when(doc.created_at) }}</dd>
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">updated_at</dt>
              <dd class="border-t border-default px-3.5 py-2">{{ when(doc.updated_at) }}</dd>
              <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">content_hash</dt>
              <dd class="min-w-0 border-t border-default px-3.5 py-2">
                <code class="block truncate font-mono text-xs" :title="doc.content_hash">{{ doc.content_hash }}</code>
              </dd>
            </dl>
          </UCard>
        </div>
      </div>
    </template>
  </div>
</template>
