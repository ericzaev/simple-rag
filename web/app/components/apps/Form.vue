<script setup lang="ts">
import type { FormSubmitEvent } from '@nuxt/ui'
import type { z } from 'zod'

// The App's settings (Main mockup, "Модель и промпт"). Creates when `app` is absent, else replaces it.
// The page's save button submits it through the form id `app-form`.
const props = defineProps<{ app?: App }>()
const emit = defineEmits<{ saved: [app: App] }>()

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()

const chat = useModels('chat')
const speech = useModels('speech-to-text')
const kbs = ref<KnowledgeBase[]>([])
await Promise.all([
  chat.load(),
  speech.load(),
  api.GET('/api/knowledge-bases').then(r => (kbs.value = r.data?.items ?? [])).catch(() => {}), // network failure: onError toasted
])

const schema = computed(() => appSchema(t))
type State = z.output<typeof schema.value>
// zod drops the App's id and timestamps from the submitted data.
const state = reactive({
  name: '',
  description: '',
  system_prompt: '',
  chat_model_id: chat.models.value[0]?.id ?? '',
  ...appDefaults,
  not_found_reply: t('apps.form.notFoundDefault'),
  knowledge_base_ids: [] as string[],
  // Always present (null when off) and kept by the schema, so every save sends it: PUT replaces the
  // whole App, and leaving it out would turn voice input off.
  speech_to_text_model_id: null as string | null,
  ...props.app,
})
const modelItems = computed(() => chat.models.value.map(m => ({ value: m.id, label: chat.label(m) })))
const kbItems = computed(() => kbs.value.map(k => ({ value: k.id, label: k.name })))
const speechItems = computed(() => speech.models.value.map(m => ({ value: m.id, label: speech.label(m) })))
// Main mockup: a "Включён" checkbox and the Model; the App carries only the Model, set or null.
// Turning voice back on restores the last Model chosen.
let lastSpeechModel = state.speech_to_text_model_id
watch(() => state.speech_to_text_model_id, id => id && (lastSpeechModel = id))
const voice = computed({
  get: () => !!state.speech_to_text_model_id,
  set: on => (state.speech_to_text_model_id = on ? (lastSpeechModel ?? speech.models.value[0]?.id ?? null) : null),
})
const kbName = (id: string) => kbs.value.find(k => k.id === id)?.name ?? '—'

// Mockup: label column 180px on the left, stacked on a phone.
const row = { root: 'flex-col justify-start gap-1 sm:flex-row sm:items-center sm:gap-5', wrapper: 'sm:w-[180px] sm:shrink-0', container: 'w-full min-w-0 max-w-[480px]' }
// Mockup: multi-line text sits in a box, not on an underline.
const boxed = 'rounded-md border border-line px-2.5 py-2 break-normal'
const small = { label: 'text-[11px] font-normal text-muted' }

const form = useTemplateRef('form')
const duplicateId = ref<string>()
watch(() => state.name, () => (duplicateId.value = undefined))

async function save(e: FormSubmitEvent<State>) {
  const { data, error } = props.app
    ? await api.PUT('/api/apps/{id}', { params: { path: { id: props.app.id } }, body: e.data })
    : await api.POST('/api/apps', { body: e.data })
  if (!data) {
    const body = errorBody(error)
    if (body?.code === 'name_taken') {
      form.value?.setErrors([{ name: 'name', message: t('apps.form.nameTaken') }])
      duplicateId.value = body.existing_id
    }
    else showError(error, form.value ?? undefined)
    return
  }
  toast.add({ color: 'success', title: t(props.app ? 'apps.form.saved' : 'apps.form.created', { name: data.name }) })
  emit('saved', data)
}
</script>

<template>
  <UForm id="app-form" ref="form" novalidate :schema="schema" :state="state" class="flex min-w-0 flex-col gap-6" @submit="save">
    <UCard variant="outline">
      <template #header>
        <h2 class="text-base font-medium text-highlighted">{{ t('apps.form.general') }}</h2>
      </template>
      <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
        <UFormField :label="t('apps.fields.name')" name="name">
          <UInput v-model="state.name" autocomplete="off" class="w-full" />
          <template #error="{ error }">
            {{ error }}
            <ULink v-if="duplicateId" :to="`/apps/${duplicateId}`" raw class="link">{{ t('apps.form.showExisting') }}</ULink>
          </template>
        </UFormField>
        <UFormField :label="t('apps.fields.description')" name="description">
          <UInput v-model="state.description" autocomplete="off" class="w-full" />
        </UFormField>
      </div>
    </UCard>

    <UCard variant="outline">
      <template #header>
        <h2 class="text-base font-medium text-highlighted">{{ t('apps.form.modelAndPrompt') }}</h2>
      </template>
      <div class="flex flex-col gap-4">
        <UAlert
          v-if="!chat.models.value.length"
          color="info"
          variant="subtle"
          icon="i-lucide-info"
          :description="t('apps.form.noModels')"
          :actions="[{ label: t('nav.providers'), color: 'neutral', variant: 'outline', to: '/providers' }]"
          role="status"
        />
        <UFormField :label="t('apps.fields.chatModel')" name="chat_model_id" orientation="horizontal" :ui="row">
          <USelect v-model="state.chat_model_id" :items="modelItems" class="w-full" />
        </UFormField>

        <fieldset class="flex flex-col gap-1 sm:flex-row sm:items-center sm:gap-5">
          <legend class="float-left text-xs font-semibold text-toned sm:w-[180px] sm:shrink-0">{{ t('apps.form.generation') }}</legend>
          <div class="grid w-full max-w-[480px] grid-cols-2 items-end gap-x-5 gap-y-3 sm:grid-cols-4">
            <UFormField :label="t('apps.fields.temperature')" name="temperature" :ui="small">
              <UInput v-model="state.temperature" type="number" min="0" max="2" step="0.1" class="w-full" />
            </UFormField>
            <UFormField :label="t('apps.fields.maxTokens')" name="max_tokens" :ui="small">
              <UInput v-model="state.max_tokens" type="number" min="1" max="1000000" step="1" class="w-full" />
            </UFormField>
            <UFormField :label="t('apps.fields.historyWindow')" name="history_window" :ui="small">
              <UInput v-model="state.history_window" type="number" min="0" max="100" step="1" class="w-full" />
            </UFormField>
            <UFormField :label="t('apps.fields.topK')" name="top_k" :ui="small">
              <UInput v-model="state.top_k" type="number" min="1" max="50" step="1" class="w-full" />
            </UFormField>
          </div>
        </fieldset>

        <UFormField :label="t('apps.fields.systemPrompt')" name="system_prompt" :help="t('apps.form.systemPromptHint')" orientation="horizontal" :ui="{ ...row, root: `${row.root} sm:items-start`, container: 'w-full min-w-0' }">
          <UTextarea v-model="state.system_prompt" :rows="4" autoresize :maxrows="16" :ui="{ base: boxed }" class="w-full" />
        </UFormField>

        <UFormField :label="t('apps.fields.knowledgeBases')" name="knowledge_base_ids" :error-pattern="/^knowledge_base_ids/" orientation="horizontal" :ui="row">
          <USelectMenu
            v-model="state.knowledge_base_ids"
            :items="kbItems"
            value-key="value"
            multiple
            :search-input="{ placeholder: t('apps.form.searchKb') }"
            class="w-full"
          >
            <span v-if="!state.knowledge_base_ids.length" class="text-muted">{{ t('apps.form.addKb') }}</span>
            <span v-else class="flex flex-wrap gap-1.5 py-0.5">
              <UBadge v-for="id in state.knowledge_base_ids" :key="id" color="info" variant="subtle">{{ kbName(id) }}</UBadge>
            </span>
          </USelectMenu>
        </UFormField>

        <UFormField :label="t('apps.fields.notFoundReply')" name="not_found_reply" :help="t('apps.form.notFoundHint')" orientation="horizontal" :ui="row">
          <UInput v-model="state.not_found_reply" autocomplete="off" class="w-full" />
        </UFormField>

        <fieldset class="flex flex-col gap-1 sm:flex-row sm:items-start sm:gap-5">
          <legend class="float-left text-xs font-semibold text-toned sm:w-[180px] sm:shrink-0 sm:pt-1.5">{{ t('apps.fields.voice') }}</legend>
          <div class="flex w-full min-w-0 max-w-[480px] flex-col gap-1">
            <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
              <UCheckbox v-model="voice" :label="t('apps.form.voiceOn')" :disabled="!voice && !speech.models.value.length" />
              <UFormField :label="t('apps.fields.speechModel')" name="speech_to_text_model_id" :ui="{ root: 'min-w-0 flex-1', label: 'sr-only' }">
                <USelectMenu
                  v-model.nullable="state.speech_to_text_model_id"
                  :items="speechItems"
                  value-key="value"
                  :search-input="false"
                  :placeholder="t('apps.fields.speechModel')"
                  :disabled="!voice"
                  class="w-full"
                />
              </UFormField>
            </div>
            <p class="text-xs text-muted">
              {{ t(speech.models.value.length ? 'apps.form.voiceHint' : 'apps.form.noSpeechModels') }}
              <ULink v-if="!speech.models.value.length" to="/providers" raw class="link">{{ t('nav.providers') }}</ULink>
            </p>
          </div>
        </fieldset>
      </div>
    </UCard>
  </UForm>
</template>
