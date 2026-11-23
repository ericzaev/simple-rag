<script setup lang="ts">
import { z } from 'zod'

// Set one Metadata Field's value on the selected Documents (bulk merge patch). All or nothing: after a
// 422 no Document changed, and the dialog says so. Mounted per opening (v-if in the parent).
const props = defineProps<{ knowledgeBaseId: string, fields: MetadataField[], docs: KbDocument[] }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ updated: [docs: KbDocument[]] }>()

const i18n = useI18n()
const { t } = i18n
const api = useApi()
const toast = useToast()
const showError = useApiErrors()

// The value sits at `metadata.<key>`, the 422 path, so the server's errors land under it like the client's.
const state = reactive({ key: props.fields[0]?.key, metadata: {} as Record<string, unknown> })
const field = computed(() => props.fields.find(f => f.key === state.key))
const fieldItems = computed(() => props.fields.map(f => ({ value: f.key, label: f.label })))
watch(() => state.key, () => (state.metadata = {}))
const schema = computed(() => z.object({ metadata: metadataSchema(field.value ? [field.value] : [], t) }))
// Allowed, but a required value removed sends the Documents to needs_metadata: say so before applying.
const removesRequired = computed(() => !!field.value?.required && isBlank(state.metadata[field.value.key]))

const form = useTemplateRef('form')
// Set after a 422: the reasons that have no field on screen (an id outside the Knowledge Base, say).
const failed = ref<string[]>()

async function apply() {
  const f = field.value
  if (!f) return
  failed.value = undefined
  const { data, error } = await api.PATCH('/api/knowledge-bases/{id}/documents', {
    params: { path: { id: props.knowledgeBaseId } },
    // Blank removes the value: that is what an empty field means here.
    body: { document_ids: props.docs.map(d => d.id), metadata: { [f.key]: isBlank(state.metadata[f.key]) ? null : state.metadata[f.key] } },
  })
  if (data) {
    toast.add({ color: 'success', title: t('documents.bulk.done', { label: f.label, n: data.items.length }) })
    emit('updated', data.items)
    open.value = false
    return
  }
  showError(error, form.value ?? undefined)
  const errors = fieldErrors(error)
  if (errors) failed.value = errors
    .filter(e => e.field !== `metadata.${f.key}`)
    .map((e) => {
      // document_ids.<i> not_found: the i-th selected Document is gone (deleted elsewhere, say).
      const i = e.field.match(/^document_ids\.(\d+)$/)?.[1]
      const doc = i === undefined ? undefined : props.docs[Number(i)]
      return doc ? t('documents.bulk.notFound', { title: doc.title }) : `${e.field}: ${fieldMessage(i18n, e)}`
    })
}
</script>

<template>
  <UModal v-model:open="open" :title="t('documents.bulk.title')" :description="t('documents.bulk.description', { n: docs.length })">
    <template #body>
      <UForm ref="form" novalidate :schema="schema" :state="state" class="flex flex-col gap-[18px]" @submit="apply">
        <UAlert
          v-if="failed"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :title="t('documents.bulk.failed')"
          :description="failed.join(' ') || undefined"
          role="alert"
        />
        <UFormField :label="t('documents.bulk.field')" name="key">
          <USelect v-model="state.key" :items="fieldItems" class="w-full" />
        </UFormField>
        <UFormField v-if="field" :key="field.key" :label="t('documents.bulk.value')" :name="`metadata.${field.key}`" :help="t('documents.bulk.blankHint')">
          <MetadataInput v-model="state.metadata[field.key]" :field="field" />
        </UFormField>
        <UAlert
          v-if="removesRequired"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="t('metadata.removesRequired', { fields: field!.label })"
          role="status"
        />
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" @click="open = false">{{ t('common.cancel') }}</UButton>
          <UButton type="submit" loading-auto>{{ t('documents.bulk.apply') }}</UButton>
        </div>
      </UForm>
    </template>
  </UModal>
</template>
