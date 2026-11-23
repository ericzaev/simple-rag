<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent } from '@nuxt/ui'

// Add a raw-text Document. Mounted per opening (v-if in the parent), so state starts fresh.
const props = defineProps<{ knowledgeBaseId: string, fields: MetadataField[] }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ added: [doc: KbDocument] }>()

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()

// Mirrors NewTextDocument in api/openapi.yaml.
const schema = computed(() => z.object({
  title: z.string().trim().min(1, t('validation.required')).max(500, t('validation.too_long')),
  text: z.string().refine(s => s.trim() !== '', t('validation.required')).refine(s => s.length <= 1_000_000, t('validation.too_long')),
  metadata: metadataSchema(props.fields, t),
}))
type State = z.output<typeof schema.value>
// Metadata blanks are left out of the request, as on upload.
const state = reactive({ title: '', text: '', metadata: {} as Record<string, unknown> })
const form = useTemplateRef('form')
const duplicateId = ref<string>()
watch(() => state.text, () => (duplicateId.value = undefined))

async function save(e: FormSubmitEvent<State>) {
  const { data, error } = await api.POST('/api/knowledge-bases/{id}/documents', { params: { path: { id: props.knowledgeBaseId } }, body: { title: e.data.title, text: e.data.text, metadata: filledMetadata(props.fields, state.metadata) } })
  if (!data) {
    duplicateId.value = duplicateOf(error)
    if (duplicateId.value) form.value?.setErrors([{ name: 'text', message: t('errors.duplicate') }])
    else showError(error, form.value ?? undefined)
    return
  }
  toast.add({ color: 'success', title: t('documents.textForm.queued', { title: data.title }) })
  emit('added', data)
  open.value = false
}
</script>

<template>
  <UModal v-model:open="open" :title="t('documents.textForm.title')" :description="t('documents.textForm.description')" :ui="{ content: 'sm:max-w-2xl' }">
    <template #body>
      <UForm ref="form" novalidate :schema="schema" :state="state" class="flex flex-col gap-[18px]" @submit="save">
        <UFormField :label="t('documents.fields.title')" name="title">
          <UInput v-model="state.title" autocomplete="off" :placeholder="t('documents.textForm.titlePlaceholder')" class="w-full" />
        </UFormField>
        <UFormField :label="t('documents.textForm.text')" name="text" :help="t('documents.textForm.textHint')">
          <UTextarea v-model="state.text" :rows="12" autoresize :maxrows="24" :ui="{ base: 'break-normal' }" class="w-full" />
          <template #error="{ error }">
            {{ error }}
            <ULink v-if="duplicateId" :to="`/documents/${duplicateId}`" raw class="link">{{ t('documents.openExisting') }}</ULink>
          </template>
        </UFormField>
        <template v-if="fields.length">
          <h3 class="text-sm font-medium text-highlighted">{{ t('metadata.title') }}</h3>
          <MetadataFields :fields="fields" :state="state.metadata" />
        </template>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" @click="open = false">{{ t('common.cancel') }}</UButton>
          <UButton type="submit" loading-auto>{{ t('documents.textForm.submit') }}</UButton>
        </div>
      </UForm>
    </template>
  </UModal>
</template>
