<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent } from '@nuxt/ui'

// Create (no provider) or edit. Mounted per provider (:key in the page), so state starts fresh.
// The key is write-only: the field starts empty, and the saved key shows only as its mask.
const props = defineProps<{ provider?: Provider }>()
const emit = defineEmits<{
  saved: [provider: Provider, test: ConnectionTestResult | null, keyChanged: boolean]
  tested: [id: string, test: ConnectionTestResult]
  showExisting: [id: string]
  cancel: []
}>()

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()

const state = ref({ name: props.provider?.name ?? '', base_url: props.provider?.base_url ?? '', api_key: '' })
const clearKey = ref(false)
const stored = computed(() => props.provider?.api_key_mask ?? null)
const urlChanged = computed(() => !!props.provider && !sameUrl(state.value.base_url, props.provider.base_url))
// The server refuses to send a stored key to a new host (422 api_key required): ask for it again, or clear it.
const needKey = computed(() => !!stored.value && urlChanged.value && !state.value.api_key && !clearKey.value)

// Mirrors ProviderInput in api/openapi.yaml.
const schema = computed(() => z.object({
  name: z.string().trim().min(1, t('validation.required')).max(200, t('validation.too_long')),
  base_url: z.string().trim().min(1, t('validation.required')).regex(/^https?:\/\/\S+$/, t('validation.invalid_format')),
  api_key: z.string().refine(() => !needKey.value, t('providers.form.keyAgain')),
}))
type State = z.output<typeof schema.value>

const form = useTemplateRef('form')
const duplicateId = ref<string>()
// A test result is only good for the values it was run with.
const test = ref<ConnectionTestResult | null>(null)
watch([state, clearKey], () => {
  test.value = null
  duplicateId.value = undefined
}, { deep: true })

function setClear(v: boolean) {
  clearKey.value = v
  state.value.api_key = ''
  form.value?.clear('api_key')
}

async function check() {
  // The saved key is used only while the URL is unchanged; anything else tests the values in the form.
  const saved = props.provider && !urlChanged.value && !state.value.api_key && !clearKey.value
  const { data, error } = saved
    ? await api.POST('/api/providers/{id}/test-connection', { params: { path: { id: props.provider!.id } } })
    : await api.POST('/api/providers/test-connection', { body: { base_url: state.value.base_url.trim(), api_key: state.value.api_key || undefined } })
  if (!data) return showError(error, form.value ?? undefined)
  test.value = data
  if (saved) emit('tested', props.provider!.id, data)
}

async function save(e: FormSubmitEvent<State>) {
  const body = {
    name: e.data.name,
    base_url: e.data.base_url,
    api_key: clearKey.value ? '' : (e.data.api_key || undefined),
  }
  const { data, error } = props.provider
    ? await api.PUT('/api/providers/{id}', { params: { path: { id: props.provider.id } }, body })
    : await api.POST('/api/providers', { body })
  if (!data) {
    const err = errorBody(error)
    if (err?.code === 'name_taken') {
      form.value?.setErrors([{ name: 'name', message: t('providers.form.nameTaken') }])
      duplicateId.value = err.existing_id
    }
    else showError(error, form.value ?? undefined)
    return
  }
  toast.add({ color: 'success', title: t(props.provider ? 'providers.form.saved' : 'providers.form.created', { name: data.name }) })
  emit('saved', data, test.value, body.api_key !== undefined)
  if (props.provider) {
    state.value.api_key = ''
    clearKey.value = false
  }
  else Object.assign(state.value, { name: '', base_url: '', api_key: '' })
  test.value = null
}
</script>

<template>
  <UCard variant="outline" class="min-w-0">
    <template #header>
      <h2 class="text-base font-medium text-highlighted">
        {{ provider ? t('providers.form.editTitle', { name: provider.name }) : t('providers.form.newTitle') }}
      </h2>
      <UButton v-if="provider" color="neutral" variant="ghost" class="ms-auto" @click="emit('cancel')">{{ t('common.cancel') }}</UButton>
    </template>
    <UForm ref="form" novalidate :schema="schema" :state="state" class="flex flex-col gap-[18px]" @submit="save">
      <UFormField :label="t('providers.form.name')" name="name">
        <UInput v-model="state.name" autocomplete="off" :placeholder="t('providers.form.namePlaceholder')" class="w-full" />
        <template #error="{ error }">
          {{ error }}
          <UButton v-if="duplicateId" variant="link" class="h-auto px-0" @click="emit('showExisting', duplicateId)">
            {{ t('providers.form.showExisting') }}
          </UButton>
        </template>
      </UFormField>
      <UFormField :label="t('providers.fields.baseUrl')" name="base_url" :help="t('providers.form.baseUrlHint')">
        <UInput v-model="state.base_url" type="url" autocomplete="off" :placeholder="`http://host:11434/v1`" class="w-full" />
      </UFormField>
      <UFormField :label="t('providers.fields.apiKey')" name="api_key">
        <UInput
          v-model="state.api_key"
          type="password"
          autocomplete="new-password"
          :disabled="clearKey"
          :placeholder="stored && !clearKey && !urlChanged ? stored : undefined"
          class="w-full"
        />
        <template #help>
          <span v-if="clearKey">{{ t('providers.form.keyCleared') }}</span>
          <span v-else-if="stored">{{ t('providers.form.keyStored', { mask: stored }) }}</span>
          <span v-else>{{ t('providers.form.keyHint') }}</span>
        </template>
      </UFormField>
      <div v-if="stored" class="-mt-3">
        <UButton v-if="clearKey" variant="link" class="h-auto px-0" @click="setClear(false)">{{ t('providers.form.keepKey') }}</UButton>
        <UButton v-else variant="link" color="error" class="h-auto px-0" @click="setClear(true)">{{ t('providers.form.clearKey') }}</UButton>
      </div>
      <UAlert
        v-if="needKey"
        color="warning"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :description="t('providers.form.keyRequired')"
        role="status"
      />
      <UAlert
        v-if="test"
        :color="test.ok ? 'success' : 'error'"
        variant="subtle"
        :icon="test.ok ? 'i-lucide-circle-check' : 'i-lucide-circle-alert'"
        :description="test.ok ? t('providers.form.testOk', { n: test.models?.length ?? 0 }) : t('providers.form.testFailed', { reason: testReason(test) })"
        role="status"
      />
      <div class="flex flex-wrap gap-3">
        <UButton variant="outline" loading-auto @click="check">{{ t('providers.check') }}</UButton>
        <UButton type="submit" loading-auto>{{ t('providers.form.save') }}</UButton>
      </div>
    </UForm>
  </UCard>
</template>
