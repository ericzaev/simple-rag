<script setup lang="ts">
import { z } from 'zod'

// Upload files to a Knowledge Base: the parent calls pick(); each file is its own request, sent one
// after another, with its own outcome. Accepted Documents go to the parent, whose list polls them.
// With a Metadata Field schema, pick() first asks for the values, which go with every file picked; the
// dialog stays open while those files upload, so a Metadata 422 shows under its fields as well as on the rows.
const props = defineProps<{ knowledgeBase: KnowledgeBase, fields: MetadataField[] }>()
const emit = defineEmits<{ added: [doc: KbDocument] }>()

const i18n = useI18n()
const { t, locale } = i18n
const api = useApi()
const showError = useApiErrors()
const speech = useModels('speech-to-text')
let speechLoaded: Promise<void> | undefined

interface Row { key: number, name: string, size: number, outcome: UploadOutcome, id?: string, message?: string, metaErrors?: FieldError[] }
const rows = ref<Row[]>([])
const busy = computed(() => rows.value.some(r => r.outcome === 'waiting' || r.outcome === 'uploading'))

const input = useTemplateRef('input')
const metaOpen = ref(false)
const metaForm = useTemplateRef('metaForm')
// Kept between openings, so the next batch starts from the last values. Named `metadata.<key>` like the 422 paths.
const meta = reactive({ metadata: {} as Record<string, unknown> })
const metaSchema = computed(() => z.object({ metadata: metadataSchema(props.fields, t) }))
const sending = ref(false)
// The file picker opens only from the user's gesture, which Safari and older Firefox drop across an await:
// check the values synchronously, then click, all in the same handler. UForm still shows the errors.
function choose() {
  const checked = metaSchema.value.safeParse(meta)
  if (checked.success) return input.value?.click()
  metaForm.value?.setErrors(checked.error.issues.map(i => ({ name: i.path.join('.'), message: i.message })))
}
defineExpose({ pick: () => (props.fields.length ? (metaOpen.value = true) : input.value?.click()) })

let queue: Promise<unknown> = Promise.resolve()
let seq = 0
async function picked(e: Event) {
  const el = e.target as HTMLInputElement
  const metadata = filledMetadata(props.fields, meta.metadata)
  const batch = [...el.files ?? []].map((file) => {
    const row = reactive<Row>({ key: seq++, name: file.name, size: file.size, outcome: 'waiting' })
    rows.value.push(row)
    // ponytail: one file at a time keeps 50 MB uploads from competing; run a few in parallel if big batches feel slow.
    queue = queue.then(() => upload(file, metadata, row))
    return row
  })
  el.value = '' // so picking the same file again still fires change
  if (!metaOpen.value || !batch.length) return
  sending.value = true
  await queue
  sending.value = false
  // Every file carried the same values, so one file's Metadata errors are the batch's.
  const errors = batch.find(r => r.metaErrors)?.metaErrors
  if (!errors) metaOpen.value = false
  else metaForm.value?.setErrors(errors.map(f => ({ name: f.field, message: fieldMessage(i18n, f) })))
}

// A 422 on the Metadata names the field by its label, all errors at once.
const label = (field: string) => props.fields.find(f => `metadata.${f.key}` === field)?.label ?? field

async function upload(file: File, metadata: Metadata, row: Row) {
  // The server would refuse it as a missing file; say what is actually wrong without the round trip.
  if (file.size === 0) return Object.assign(row, { outcome: 'error', message: t('documents.upload.empty') })
  row.outcome = 'uploading'
  const body = new FormData()
  // The server reads the parts in order and checks the Metadata before storing the file: metadata comes first.
  if (Object.keys(metadata).length) body.append('metadata', JSON.stringify(metadata))
  body.append('file', file)
  try {
    // openapi-fetch sends FormData as is and lets the browser set the boundary; the generated type says string for binary.
    const { data, error, response } = await api.POST('/api/knowledge-bases/{id}/documents/upload', {
      params: { path: { id: props.knowledgeBase.id } },
      body: body as unknown as { file: string },
    })
    if (data) {
      Object.assign(row, { outcome: 'accepted', id: data.id })
      emit('added', data)
      return
    }
    const existing = duplicateOf(error)
    if (existing) return Object.assign(row, { outcome: 'duplicate', id: existing })
    // By status, not body: a proxy in front may answer 413 with its own HTML.
    if (response.status === 413) {
      if (errorBody(error)?.code !== 'audio_too_large') return (row.outcome = 'too_large')
      row.outcome = 'audio_too_large'
      // Name the Model's limit in the UI language; if the Model can't be found, the server's message names it.
      await (speechLoaded ??= speech.load())
      if (!speech.models.value.length) speechLoaded = undefined // a failed or empty load: try again next time
      const m = props.knowledgeBase.speech_to_text_model_id ? speech.find(props.knowledgeBase.speech_to_text_model_id) : undefined
      row.message = m?.max_file_size_bytes
        ? t('documents.upload.audioLimit', { model: m.name, size: formatSize(m.max_file_size_bytes, locale.value) })
        : errorBody(error)?.message
      return
    }
    row.outcome = 'error'
    // A proxy's HTML error arrives as a string: only our JSON body has fields; the rest falls to the toast.
    const fields = fieldErrors(error) ?? []
    if (fields.some(f => f.code === 'unsupported_file_type')) row.outcome = 'unsupported'
    else if (fields.some(f => f.code === 'speech_to_text_model_required')) Object.assign(row, { outcome: 'no_speech_model', message: t('documents.upload.noSpeechModel') })
    else if (fields.some(f => f.field.startsWith('metadata'))) {
      row.metaErrors = fields
      row.message = fields.map(f => `${label(f.field)}: ${fieldMessage(i18n, f)}`).join('; ')
    }
    else if (fields[0]) row.message = fieldMessage(i18n, fields[0])
    else showError(error) // anything unexpected: the shared toast with the request id
  }
  catch {
    row.outcome = 'error' // network failure: the client's onError already showed a toast
  }
}
</script>

<template>
  <div>
    <input
      ref="input"
      type="file"
      multiple
      :accept="uploadAccept"
      class="sr-only"
      tabindex="-1"
      aria-hidden="true"
      @change="picked"
    >
    <UModal v-model:open="metaOpen" :title="t('documents.upload.title')" :description="t('documents.upload.metadataHint')">
      <template #body>
        <UForm ref="metaForm" novalidate :schema="metaSchema" :state="meta" class="flex flex-col gap-[18px]">
          <MetadataFields :fields="fields" :state="meta.metadata" />
          <div class="flex justify-end gap-2">
            <UButton color="neutral" variant="outline" @click="metaOpen = false">{{ t('common.cancel') }}</UButton>
            <UButton icon="i-lucide-upload" :loading="sending" @click="choose">{{ t('documents.upload.choose') }}</UButton>
          </div>
        </UForm>
      </template>
    </UModal>
    <UCard v-if="rows.length" variant="outline" class="mt-4" :ui="{ body: 'p-0 sm:p-0' }">
      <template #header>
        <div class="flex w-full flex-wrap items-center gap-3">
          <h2 class="text-base font-medium text-highlighted">{{ t('documents.upload.title') }}</h2>
          <span class="text-xs text-muted">{{ t('documents.upload.formats') }}</span>
          <UButton v-if="!busy" color="neutral" variant="ghost" class="ms-auto" @click="rows = []">{{ t('documents.upload.hide') }}</UButton>
        </div>
      </template>
      <ul aria-live="polite">
        <li v-for="r in rows" :key="r.key" class="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-default px-4 py-2 text-[13px] first:border-t-0">
          <ULink v-if="r.outcome === 'accepted'" :to="`/documents/${r.id}`" raw class="link min-w-0 break-words font-medium">{{ r.name }}</ULink>
          <span v-else class="min-w-0 break-words font-medium">{{ r.name }}</span>
          <span class="tabular-nums text-muted">{{ formatSize(r.size, locale) }}</span>
          <span class="ms-auto flex flex-wrap items-center gap-3">
            <span v-if="r.message" class="text-xs text-failure">{{ r.message }}</span>
            <ULink v-if="r.outcome === 'no_speech_model'" :to="`/knowledge-bases/${knowledgeBase.id}/settings`" raw class="link text-xs">{{ t('documents.upload.openSettings') }}</ULink>
            <ULink v-if="r.outcome === 'duplicate'" :to="`/documents/${r.id}`" raw class="link text-xs">{{ t('documents.openExisting') }}</ULink>
            <UBadge
              v-bind="uploadOutcomeBadge[r.outcome]"
              :icon="r.outcome === 'uploading' ? 'i-lucide-loader-circle' : undefined"
              :ui="{ leadingIcon: 'size-3 animate-spin motion-reduce:animate-none' }"
            >
              {{ t(`documents.upload.outcome.${r.outcome}`) }}
            </UBadge>
          </span>
        </li>
      </ul>
    </UCard>
  </div>
</template>
