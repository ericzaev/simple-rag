<script setup lang="ts">
import { z } from 'zod'

// A Document: status, error, its Chunks in text order, its Metadata (a form built from the Knowledge
// Base's schema) and System Fields. An Admin can disable or delete it, and edit or disable single Chunks.
definePageMeta({ layout: 'admin' })

const { t, locale } = useI18n()
const api = useApi()
const toast = useToast()
const route = useRoute()
const id = route.params.id as string
const showError = useApiErrors()
const when = useWhen()

const doc = ref<KbDocument>()
// Chunks can be edited or toggled only once indexed (the server's 409 not_indexed otherwise).
const editable = computed(() => !!doc.value && ['ready', 'needs_metadata', 'disabled'].includes(doc.value.status))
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

// Drive the toggle from `enabled`: a Document disabled mid-indexing keeps its status.
async function setEnabled(enabled: boolean) {
  const { data, error } = await api.PATCH('/api/documents/{id}', { params: { path: { id } }, body: { enabled } })
  if (!data) return showError(error)
  doc.value = data
  toast.add({ color: 'success', title: t(enabled ? 'documents.enabledToast' : 'documents.disabledToast') })
}

const deleting = ref(false)
function deleted() {
  toast.add({ color: 'success', title: t('documents.deleted', { title: doc.value!.title }) })
  return navigateTo(`/knowledge-bases/${doc.value!.knowledge_base_id}`)
}

// One Chunk edited at a time, as raw text: Image markers stay as they are.
const editing = ref<string>()
const draft = reactive({ text: '' })
// Mirrors ChunkPatch.text: 1..100000, and not blank or nothing but markers.
const draftSchema = computed(() => z.object({
  text: z.string().max(100000, t('validation.too_long')).refine(s => splitImages(s).some(p => p.text?.trim()), t('validation.required')),
}))
// In a v-for, so an array; only the edited Chunk renders one.
const chunkForm = useTemplateRef<{ setErrors: (errors: { name: string, message: string }[]) => void }[]>('chunkForm')
const draftImages = computed(() => splitImages(draft.text).flatMap(p => p.image ?? []))
function edit(c: Chunk) {
  editing.value = c.id
  draft.text = c.text
}
// A 409 `not_indexed` and other errors are toasts; a 422 on `text` goes under the editor.
async function patchChunk(c: Chunk, body: ChunkPatch) {
  const { data, error } = await api.PATCH('/api/documents/{id}/chunks/{chunk_id}', { params: { path: { id, chunk_id: c.id } }, body })
  if (!data) return showError(error, body.text !== undefined ? chunkForm.value?.[0] : undefined)
  chunks.value = chunks.value.map(x => (x.id === data.id ? data : x))
  if (body.text !== undefined) editing.value = undefined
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
  doc.value = data
  // Done, whichever way (ready, disabled, failed, needs_metadata): its Chunks may have changed.
  if (!inProgress(data.status)) await loadChunks()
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
        <!-- Disabled while queued, indexing, needs_metadata or failed: the status stays, so say it too. -->
        <UBadge v-if="!doc.enabled && doc.status !== 'disabled'" v-bind="documentStatusBadge.disabled">{{ t('documents.status.disabled') }}</UBadge>
        <div class="ms-auto flex flex-wrap gap-3">
          <!-- A plain link: same origin, so the session cookie goes along, and the server sends it as an attachment. -->
          <UButton v-if="doc.file_name" :to="`/api/documents/${doc.id}/file`" external download variant="outline" icon="i-lucide-download">
            {{ t('documents.original') }}
          </UButton>
          <UButton variant="outline" :icon="doc.enabled ? 'i-lucide-eye-off' : 'i-lucide-eye'" loading-auto @click="setEnabled(!doc.enabled)">
            {{ t(doc.enabled ? 'documents.disable' : 'documents.enable') }}
          </UButton>
          <UButton color="error" variant="outline" icon="i-lucide-trash-2" @click="deleting = true">{{ t('common.delete') }}</UButton>
        </div>
      </div>
      <ProvidersDeleteConfirm
        v-model:open="deleting"
        :title="t('documents.deleteConfirm.title', { title: doc.title })"
        :description="t('documents.deleteConfirm.description')"
        :remove="() => api.DELETE('/api/documents/{id}', { params: { path: { id } } })"
        @deleted="deleted"
      />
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
            <article v-for="c in chunks" :key="c.id" class="rounded-md border" :class="editing === c.id ? 'border-2 border-primary bg-card' : c.enabled ? 'border-default bg-card' : 'border-default bg-default'">
              <div class="flex min-h-10 flex-wrap items-center gap-2.5 border-b border-default py-1 ps-3.5 pe-2 text-xs text-toned">
                <span class="font-semibold">{{ t('chunks.n', { n: c.position + 1 }) }}<template v-if="editing === c.id"> · {{ t('chunks.editing') }}</template></span>
                <template v-if="editing !== c.id">
                  <span class="tabular-nums">{{ t('chunks.tokens', { n: c.token_count }) }}</span>
                  <UBadge v-if="!c.enabled" v-bind="documentStatusBadge.disabled">{{ t('chunks.disabled') }}</UBadge>
                  <span class="ms-auto flex">
                    <!-- The server takes Chunk edits only once the Document is indexed (409 not_indexed otherwise). -->
                    <UButton variant="ghost" size="sm" icon="i-lucide-pencil" :disabled="!editable" @click="edit(c)">{{ t('chunks.edit') }}</UButton>
                    <UButton variant="ghost" size="sm" :icon="c.enabled ? 'i-lucide-eye-off' : 'i-lucide-eye'" :disabled="!editable" loading-auto @click="patchChunk(c, { enabled: !c.enabled })">
                      {{ t(c.enabled ? 'chunks.disable' : 'chunks.enable') }}
                    </UButton>
                  </span>
                </template>
              </div>
              <UForm v-if="editing === c.id" ref="chunkForm" novalidate :schema="draftSchema" :state="draft" class="flex flex-col gap-2 px-3.5 py-3" @submit="patchChunk(c, { text: draft.text })">
                <UFormField name="text" :label="t('chunks.textLabel', { n: c.position + 1 })" :help="t('chunks.editHint')" :ui="{ label: 'sr-only' }">
                  <UTextarea v-model="draft.text" autoresize :rows="3" :maxrows="20" class="w-full" :ui="{ base: 'font-mono text-xs' }" />
                </UFormField>
                <div v-if="draftImages.length" class="flex flex-wrap gap-2">
                  <ContentImage v-for="img in draftImages" :id="img" :key="img" :alt="t('images.alt')" class="h-14 min-w-14 p-1" />
                </div>
                <div class="flex gap-2">
                  <UButton type="submit" size="sm" loading-auto>{{ t('chunks.save') }}</UButton>
                  <UButton variant="ghost" size="sm" @click="editing = undefined">{{ t('common.cancel') }}</UButton>
                </div>
              </UForm>
              <p v-else class="whitespace-pre-wrap break-words px-3.5 py-3 text-[13px]" :class="{ 'text-muted': !c.enabled }"><ContentChunkText :text="c.text" images /></p>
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
