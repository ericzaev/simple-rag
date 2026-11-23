<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent, RadioGroupItem } from '@nuxt/ui'

// Register (no model) or edit a Model. Mounted per opening (v-if in the parent), so state starts fresh.
// The fields follow the type, and the type is fixed once registered.
const props = defineProps<{ providerId: string, model?: Model, suggestions: string[] }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [model: Model], showExisting: [id: string] }>()

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()

const types: Model['type'][] = ['chat', 'embedding', 'speech-to-text']
const typeItems = computed<RadioGroupItem[]>(() => types.map(value => ({
  value,
  label: t(`providers.models.type.${value}`),
  description: t(`providers.models.typeHint.${value}`),
})))

const m = props.model
const state = reactive({
  name: m?.name ?? '',
  type: m?.type ?? 'chat' as Model['type'],
  structured_output: m?.structured_output ?? false,
  stream_usage: m?.stream_usage ?? false,
  max_input_tokens: m?.max_input_tokens ?? undefined,
  max_file_size_mb: m?.max_file_size_bytes ? m.max_file_size_bytes / MB : 25,
})

// Mirrors NewModel / ModelUpdate in api/openapi.yaml.
const schema = computed(() => z.object({
  name: z.string().trim().min(1, t('validation.required')).max(200, t('validation.too_long')),
  type: z.enum(types),
  structured_output: z.boolean(),
  stream_usage: z.boolean(),
  max_input_tokens: z.number().int(t('validation.invalid_type')).min(1, t('validation.out_of_range')).optional(),
  max_file_size_mb: z.number().positive(t('validation.out_of_range')).optional(),
}).refine(s => s.type !== 'speech-to-text' || s.max_file_size_mb !== undefined, { path: ['max_file_size_mb'], message: t('validation.required') }))
type State = z.output<typeof schema.value>

const form = useTemplateRef('form')
const duplicateId = ref<string>()
watch(() => state.name, () => (duplicateId.value = undefined))
// The server names the size in bytes; the form asks in MB.
const formErrors = {
  setErrors: (errs: { name: string, message: string }[]) =>
    form.value?.setErrors(errs.map(e => (e.name === 'max_file_size_bytes' ? { ...e, name: 'max_file_size_mb' } : e))),
}

async function save(e: FormSubmitEvent<State>) {
  const s = e.data
  // Only the capabilities of this type are sent: anything else is a 422 not_applicable.
  const body = {
    name: s.name,
    structured_output: s.type === 'chat' && s.structured_output,
    stream_usage: s.type === 'chat' && s.stream_usage,
    max_input_tokens: s.type === 'embedding' ? s.max_input_tokens : undefined,
    max_file_size_bytes: s.type === 'speech-to-text' && s.max_file_size_mb ? Math.round(s.max_file_size_mb * MB) : undefined,
  }
  const { data, error } = props.model
    ? await api.PUT('/api/models/{id}', { params: { path: { id: props.model.id } }, body })
    : await api.POST('/api/providers/{id}/models', { params: { path: { id: props.providerId } }, body: { ...body, type: s.type } })
  if (!data) {
    const err = errorBody(error)
    if (err?.code === 'name_taken') {
      form.value?.setErrors([{ name: 'name', message: t('providers.models.form.nameTaken') }])
      duplicateId.value = err.existing_id
    }
    else showError(error, formErrors)
    return
  }
  toast.add({ color: 'success', title: t(props.model ? 'providers.models.form.saved' : 'providers.models.form.created', { name: data.name }) })
  emit('saved', data)
  open.value = false
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="model ? t('providers.models.form.editTitle', { name: model.name }) : t('providers.models.form.newTitle')"
    :description="t('providers.models.form.description')"
  >
    <template #body>
      <UForm ref="form" novalidate :schema="schema" :state="state" class="flex flex-col gap-[18px]" @submit="save">
        <UFormField
          :label="t('providers.models.fields.name')"
          name="name"
          :help="suggestions.length ? t('providers.models.form.suggestionsHint') : t('providers.models.form.nameHint')"
        >
          <UInput v-model="state.name" list="model-suggestions" autocomplete="off" placeholder="gpt-4o-mini" class="w-full" />
          <template #error="{ error }">
            {{ error }}
            <UButton v-if="duplicateId" variant="link" class="h-auto px-0" @click="emit('showExisting', duplicateId)">
              {{ t('providers.form.showExisting') }}
            </UButton>
          </template>
          <datalist id="model-suggestions">
            <option v-for="s in suggestions" :key="s" :value="s" />
          </datalist>
        </UFormField>

        <UFormField v-if="model" :label="t('providers.models.fields.type')" :help="t('providers.models.form.typeFixed')">
          <UInput :model-value="t(`providers.models.type.${model.type}`)" readonly class="w-full" />
        </UFormField>
        <URadioGroup v-else v-model="state.type" :legend="t('providers.models.fields.type')" :items="typeItems" name="type" />

        <template v-if="state.type === 'chat'">
          <USwitch v-model="state.structured_output" :label="t('providers.models.cap.structuredOutput')" :description="t('providers.models.form.structuredOutputHint')" />
          <USwitch v-model="state.stream_usage" :label="t('providers.models.cap.streamUsage')" :description="t('providers.models.form.streamUsageHint')" />
        </template>
        <UFormField v-else-if="state.type === 'embedding'" :label="t('providers.models.form.maxInputTokens')" name="max_input_tokens" :help="t('providers.models.form.maxInputTokensHint')">
          <UInput v-model.optional="state.max_input_tokens" type="number" min="1" step="1" placeholder="8191" class="w-full" />
        </UFormField>
        <UFormField v-else :label="t('providers.models.form.maxFileSize')" name="max_file_size_mb" :help="t('providers.models.form.maxFileSizeHint')">
          <UInput v-model.optional="state.max_file_size_mb" type="number" min="1" step="any" class="w-full" />
        </UFormField>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" @click="open = false">{{ t('common.cancel') }}</UButton>
          <UButton type="submit" loading-auto>{{ t('providers.form.save') }}</UButton>
        </div>
      </UForm>
    </template>
  </UModal>
</template>
