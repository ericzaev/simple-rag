<script setup lang="ts">
import type { FormSubmitEvent } from '@nuxt/ui'
import type { z } from 'zod'

// "Нарезка и модель" tab: name, description, chunking, threshold, the speech-to-text Model, and changing the
// embedding Model (a background re-index; the parent page polls the Knowledge Base while it runs).
const props = defineProps<{ knowledgeBase: KnowledgeBase, model?: Model, modelLabel: string }>()
const emit = defineEmits<{ saved: [kb: KnowledgeBase] }>()

const i18n = useI18n()
const { t, locale } = i18n
const api = useApi()
const toast = useToast()
const showError = useApiErrors()
const speech = useModels('speech-to-text')
await speech.load()
const speechItems = computed(() => speech.models.value.map(m => ({ value: m.id, label: speech.label(m) })))

const schema = computed(() => kbSchema(t).refine(...overlapRule(t)))
type State = z.output<typeof schema.value>
const kb = props.knowledgeBase
const state = reactive({
  name: kb.name,
  description: kb.description,
  chunk_size: kb.chunk_size,
  chunk_overlap: kb.chunk_overlap,
  separator: kb.separator,
  score_threshold: kb.score_threshold,
  speech_to_text_model_id: kb.speech_to_text_model_id,
})
const speechModel = computed(() => (state.speech_to_text_model_id ? speech.find(state.speech_to_text_model_id) : undefined))
const separatorItems = computed(() => separators.map(value => ({ value, label: t(`knowledgeBases.separator.${value}`) })))
// The chunk-size warning follows the value being edited when the Model's limit is known;
// otherwise (or for other codes) the server's warnings for the saved settings are shown.
const liveWarning = computed(() => exceedsLimit(state.chunk_size, props.model))
const serverWarnings = computed(() => props.knowledgeBase.warnings
  .filter(w => !(w.code === 'chunk_exceeds_model_limit' && props.model?.max_input_tokens))
  .map(w => warningText(t, w, props.knowledgeBase.chunk_size, props.model)))

const form = useTemplateRef('form')
const duplicateId = ref<string>()
watch(() => state.name, () => (duplicateId.value = undefined))

async function save(e: FormSubmitEvent<State>) {
  const { data, error } = await api.PUT('/api/knowledge-bases/{id}', { params: { path: { id: props.knowledgeBase.id } }, body: {
    ...e.data,
    // PUT replaces the settings: leaving the field out would clear the Model, so always send it.
    speech_to_text_model_id: e.data.speech_to_text_model_id ?? null,
  } })
  if (!data) {
    const body = errorBody(error)
    if (body?.code === 'name_taken') {
      form.value?.setErrors([{ name: 'name', message: t('knowledgeBases.form.nameTaken') }])
      duplicateId.value = body.existing_id
    }
    else showError(error, form.value ?? undefined)
    return
  }
  toast.add({ color: 'success', title: t('knowledgeBases.settings.saved', { name: data.name }) })
  emit('saved', data)
}

// Changing the embedding Model. The Knowledge Base keeps showing its old Model until the server switches it.
const embedding = useModels('embedding')
await embedding.load()
const embeddingItems = computed(() => embedding.models.value.map(m => ({ value: m.id, label: embedding.label(m) })))
const reindex = computed(() => props.knowledgeBase.reindex)
const running = computed(() => reindex.value?.status === 'running')
// 0/0 right after the 202 (Chunks not counted yet) or for an empty Knowledge Base is not switching yet.
const switching = computed(() => running.value && reindex.value!.total > 0 && reindex.value!.done >= reindex.value!.total)
const newModelId = ref(kb.embedding_model_id)
const newModelError = ref<string>()
// 502 upstream_error: the probe embedding with the new Model failed; the provider's reason is worth showing in full.
const probeError = ref<string>()
watch(newModelId, () => {
  newModelError.value = undefined
  probeError.value = undefined
})
const changeOpen = ref(false)

async function changeModel() {
  const id = props.knowledgeBase.id
  const { data, error } = await api.PUT('/api/knowledge-bases/{id}/embedding-model', { params: { path: { id } }, body: { embedding_model_id: newModelId.value } })
  changeOpen.value = false
  if (data) {
    emit('saved', data)
    return
  }
  const field = fieldErrors(error)?.find(e => e.field === 'embedding_model_id')
  const body = errorBody(error)
  if (field) newModelError.value = fieldMessage(i18n, field)
  else if (body?.code === 'upstream_error') probeError.value = body.message
  else showError(error)
  // Someone else started one: show it.
  if (body?.code === 'reindex_in_progress') {
    const fresh = await api.GET('/api/knowledge-bases/{id}', { params: { path: { id } } })
    if (fresh.data) emit('saved', fresh.data)
  }
}

const deleteOpen = ref(false)
async function deleted() {
  toast.add({ color: 'success', title: t('knowledgeBases.delete.done', { name: props.knowledgeBase.name }) })
  await navigateTo('/knowledge-bases')
}
</script>

<template>
  <div class="mt-6 flex flex-wrap items-start gap-6">
    <UForm
      ref="form"
      novalidate
      :schema="schema"
      :state="state"
      class="flex min-w-0 flex-[999_1_560px] flex-col gap-6"
      @submit="save"
    >
      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.settings.general') }}</h2>
        </template>
        <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
          <UFormField :label="t('knowledgeBases.fields.name')" name="name">
            <UInput v-model="state.name" autocomplete="off" class="w-full" />
            <template #error="{ error }">
              {{ error }}
              <ULink v-if="duplicateId" :to="`/knowledge-bases/${duplicateId}`" raw class="link">{{ t('knowledgeBases.form.showExisting') }}</ULink>
            </template>
          </UFormField>
          <UFormField :label="t('knowledgeBases.fields.description')" name="description">
            <UInput v-model="state.description" autocomplete="off" class="w-full" />
          </UFormField>
        </div>
      </UCard>

      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.settings.chunking') }}</h2>
        </template>
        <div class="grid grid-cols-1 gap-5 sm:grid-cols-3">
          <UFormField :label="t('knowledgeBases.fields.chunkSize')" name="chunk_size">
            <UInput v-model="state.chunk_size" type="number" min="1" max="32768" step="1" class="w-full" />
          </UFormField>
          <UFormField :label="t('knowledgeBases.fields.chunkOverlap')" name="chunk_overlap">
            <UInput v-model="state.chunk_overlap" type="number" min="0" step="1" class="w-full" />
          </UFormField>
          <UFormField :label="t('knowledgeBases.fields.separator')" name="separator">
            <USelect v-model="state.separator" :items="separatorItems" class="w-full" />
          </UFormField>
        </div>
        <UAlert
          v-if="liveWarning"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="t('knowledgeBases.warnings.chunk_exceeds_model_limit', { size: state.chunk_size, max: model?.max_input_tokens })"
          class="mt-4"
          role="status"
        />
        <UAlert
          v-for="text in serverWarnings"
          :key="text"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="text"
          class="mt-4"
          role="status"
        />
        <p v-if="!liveWarning && model?.max_input_tokens" class="mt-4 text-xs text-muted">
          {{ t('knowledgeBases.settings.withinLimit', { n: model.max_input_tokens }) }}
        </p>
        <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('knowledgeBases.settings.appliesLater')" class="mt-4" role="status" />
      </UCard>

      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.settings.search') }}</h2>
        </template>
        <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
          <UFormField :label="t('knowledgeBases.fields.scoreThreshold')" name="score_threshold" :help="t('knowledgeBases.form.thresholdHint')">
            <UInput v-model="state.score_threshold" type="number" min="0" max="1" step="0.01" class="w-full" />
          </UFormField>
        </div>
      </UCard>

      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.settings.speech') }}</h2>
        </template>
        <UAlert
          v-if="!speech.models.value.length"
          color="info"
          variant="subtle"
          icon="i-lucide-info"
          :description="t('knowledgeBases.settings.noSpeechModels')"
          :actions="[{ label: t('nav.providers'), color: 'neutral', variant: 'outline', to: '/providers' }]"
          class="mb-5"
          role="status"
        />
        <div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
          <UFormField
            :label="t('knowledgeBases.fields.speechModel')"
            name="speech_to_text_model_id"
            :help="speechModel?.max_file_size_bytes ? t('knowledgeBases.settings.speechLimit', { size: formatSize(speechModel.max_file_size_bytes, locale) }) : undefined"
          >
            <USelectMenu
              v-model.nullable="state.speech_to_text_model_id"
              :items="speechItems"
              value-key="value"
              :placeholder="t('knowledgeBases.settings.speechNone')"
              :search-input="false"
              clear
              class="w-full"
            />
          </UFormField>
        </div>
        <p class="mt-4 text-xs text-muted">{{ t('knowledgeBases.settings.speechHint') }}</p>
      </UCard>

      <div>
        <UButton type="submit" loading-auto>{{ t('knowledgeBases.settings.save') }}</UButton>
      </div>

      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.delete.section') }}</h2>
        </template>
        <p class="mb-4 text-[13px] text-toned">{{ t('knowledgeBases.delete.hint') }}</p>
        <UButton color="error" variant="outline" @click="deleteOpen = true">{{ t('knowledgeBases.delete.action') }}</UButton>
      </UCard>
    </UForm>

    <div class="flex min-w-0 flex-[1_1_360px] flex-col gap-6">
      <UCard variant="outline" :ui="{ body: 'p-0 sm:p-0' }">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.fields.embeddingModel') }}</h2>
        </template>
        <dl class="grid grid-cols-[130px_minmax(0,1fr)] text-[13px]">
          <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('knowledgeBases.settings.currentModel') }}</dt>
          <dd class="min-w-0 border-t border-default px-3.5 py-2">{{ modelLabel }}</dd>
          <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('knowledgeBases.settings.dimensions') }}</dt>
          <dd class="border-t border-default px-3.5 py-2 tabular-nums">{{ knowledgeBase.vector_size }}</dd>
          <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('knowledgeBases.settings.maxInput') }}</dt>
          <dd class="border-t border-default px-3.5 py-2 tabular-nums">{{ model?.max_input_tokens ?? t('knowledgeBases.settings.unknown') }}</dd>
        </dl>
        <div class="flex flex-col gap-4 border-t border-default p-5">
          <UFormField
            :label="t('knowledgeBases.reindex.newModel')"
            name="embedding_model_id"
            :error="newModelError"
            :help="running ? t('knowledgeBases.reindex.pickerLocked') : undefined"
          >
            <USelect v-model="newModelId" :items="embeddingItems" :disabled="running" class="w-full" />
          </UFormField>
          <UAlert
            v-if="probeError"
            color="error"
            variant="subtle"
            icon="i-lucide-circle-alert"
            :title="t('knowledgeBases.reindex.probeFailed')"
            :description="probeError"
            role="alert"
          />
          <UAlert v-if="!running" color="warning" variant="subtle" icon="i-lucide-triangle-alert" :description="t('knowledgeBases.reindex.hint')" role="status" />
          <div>
            <UButton :disabled="running || !newModelId || newModelId === knowledgeBase.embedding_model_id" @click="changeOpen = true">{{ t('knowledgeBases.reindex.action') }}</UButton>
          </div>
        </div>
      </UCard>

      <UCard v-if="reindex" variant="outline">
        <template #header>
          <div class="flex flex-wrap items-center gap-3">
            <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.reindex.section') }}</h2>
            <UBadge v-if="running" color="info" variant="subtle" class="ms-auto">
              {{ t(switching ? 'knowledgeBases.reindex.switching' : 'knowledgeBases.reindex.running') }}
            </UBadge>
          </div>
        </template>
        <div v-if="running" class="flex flex-col gap-2" role="status">
          <div class="flex flex-wrap justify-between gap-2 text-[13px]">
            <span class="min-w-0">{{ t('knowledgeBases.reindex.target', { model: embedding.label(embedding.find(reindex.embedding_model_id ?? '')) }) }}</span>
            <span class="tabular-nums">{{ t('knowledgeBases.reindex.progress', { done: reindex.done, total: reindex.total }) }}</span>
          </div>
          <KnowledgeBasesReindexBar :reindex="reindex" size="sm" :aria-label="t('knowledgeBases.reindex.section')" />
          <span class="text-xs text-muted">{{ t(switching ? 'knowledgeBases.reindex.switchingHint' : 'knowledgeBases.reindex.runningHint') }}</span>
        </div>
        <UAlert
          v-else
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :title="t('knowledgeBases.reindex.failed')"
          :description="`${reindex.error ?? ''} ${t('knowledgeBases.reindex.failedHint')}`.trim()"
          role="alert"
        />
      </UCard>
    </div>

    <UModal
      v-model:open="changeOpen"
      :title="t('knowledgeBases.reindex.confirmTitle', { model: embedding.label(embedding.find(newModelId)) })"
      :description="t('knowledgeBases.reindex.confirmBody', { model: embedding.label(embedding.find(newModelId)), current: modelLabel, n: knowledgeBase.document_count })"
    >
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <UButton color="neutral" variant="outline" @click="changeOpen = false">{{ t('common.cancel') }}</UButton>
          <UButton loading-auto @click="changeModel">{{ t('knowledgeBases.reindex.action') }}</UButton>
        </div>
      </template>
    </UModal>

    <ProvidersDeleteConfirm
      v-model:open="deleteOpen"
      :title="t('knowledgeBases.delete.title', { name: knowledgeBase.name })"
      :description="t('knowledgeBases.delete.body', { n: knowledgeBase.document_count })"
      :remove="() => api.DELETE('/api/knowledge-bases/{id}', { params: { path: { id: knowledgeBase.id } } })"
      @deleted="deleted"
    />
  </div>
</template>
