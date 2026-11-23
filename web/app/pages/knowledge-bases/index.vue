<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent, TableColumn } from '@nuxt/ui'

definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()
useHead({ title: () => t('knowledgeBases.title') })

const embedding = useModels('embedding')
const kbs = ref<KnowledgeBase[]>([])
const loadFailed = ref(false)
async function load() {
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/knowledge-bases')
    if (data) {
      kbs.value = data.items
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  loadFailed.value = true
}
await Promise.all([load(), embedding.load()])

// A re-index's progress and switch update in place.
usePoll(() => kbs.value.some(k => k.reindex?.status === 'running'), async () => {
  const { data } = await api.GET('/api/knowledge-bases')
  if (data) kbs.value = data.items
})

const columns = computed<TableColumn<KnowledgeBase>[]>(() => [
  { accessorKey: 'name', header: t('knowledgeBases.fields.name') },
  { accessorKey: 'embedding_model_id', header: t('knowledgeBases.fields.embeddingModel') },
  { accessorKey: 'document_count', header: () => h('span', { class: 'block text-right' }, t('knowledgeBases.fields.documentCount')), meta: { class: { td: 'text-right tabular-nums' } } },
  { id: 'state', header: t('knowledgeBases.fields.state') },
])

// Create form. Mirrors NewKnowledgeBase in api/openapi.yaml.
const schema = computed(() => kbSchema(t).extend({ embedding_model_id: z.string().min(1, t('validation.required')) }).refine(...overlapRule(t)))
type State = z.output<typeof schema.value>
const state = reactive({ name: '', description: '', embedding_model_id: embedding.models.value[0]?.id ?? '', ...kbDefaults })
const model = computed(() => embedding.find(state.embedding_model_id))
const modelItems = computed(() => embedding.models.value.map(m => ({ value: m.id, label: embedding.label(m) })))
const separatorItems = computed(() => separators.map(value => ({ value, label: t(`knowledgeBases.separator.${value}`) })))

const form = useTemplateRef('form')
const nameInput = useTemplateRef('nameInput')
const duplicateId = ref<string>()
// 502 upstream_error: the probe embedding failed; the provider's reason is worth showing in full.
const upstream = ref<string>()
watch(state, () => {
  duplicateId.value = undefined
  upstream.value = undefined
})

async function create(e: FormSubmitEvent<State>) {
  const { data, error } = await api.POST('/api/knowledge-bases', { body: e.data })
  if (!data) {
    const body = errorBody(error)
    if (body?.code === 'name_taken') {
      form.value?.setErrors([{ name: 'name', message: t('knowledgeBases.form.nameTaken') }])
      duplicateId.value = body.existing_id
    }
    else if (body?.code === 'upstream_error') upstream.value = body.message
    else showError(error, form.value ?? undefined)
    return
  }
  toast.add({ color: 'success', title: t('knowledgeBases.form.created', { name: data.name }) })
  await navigateTo(`/knowledge-bases/${data.id}`)
}
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="text-xs text-muted">{{ t('nav.admin') }}</nav>
    <div class="mt-2 flex flex-wrap items-center gap-4">
      <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ t('knowledgeBases.title') }}</h1>
      <UButton icon="i-lucide-plus" class="ms-auto" @click="nameInput?.inputRef?.focus()">{{ t('knowledgeBases.add') }}</UButton>
    </div>

    <UAlert
      v-if="loadFailed"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t('knowledgeBases.loadFailed')"
      :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
      class="mt-6"
      role="alert"
    />
    <div v-else class="mt-6 min-w-0 overflow-hidden rounded-md border border-default bg-card">
      <UTable
        :data="kbs"
        :columns="columns"
        :ui="{ th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-2.5 text-[13px] text-default' }"
      >
        <template #empty>
          <div class="flex flex-col items-center gap-3 py-6">
            <span class="text-muted">{{ t('knowledgeBases.empty') }}</span>
            <span class="text-xs text-muted">{{ t('knowledgeBases.emptyHint') }}</span>
            <UButton icon="i-lucide-plus" @click="nameInput?.inputRef?.focus()">{{ t('knowledgeBases.emptyAction') }}</UButton>
          </div>
        </template>
        <template #name-cell="{ row }">
          <ULink :to="`/knowledge-bases/${row.original.id}`" raw class="link font-medium">{{ row.original.name }}</ULink>
          <div v-if="row.original.description" class="text-xs text-muted">{{ row.original.description }}</div>
        </template>
        <template #embedding_model_id-cell="{ row }">
          {{ embedding.label(embedding.find(row.original.embedding_model_id)) }}
        </template>
        <template #state-cell="{ row }">
          <div v-if="row.original.reindex?.status === 'running'" class="flex max-w-40 flex-col gap-1.5">
            <UBadge color="info" variant="subtle" class="self-start">{{ t('knowledgeBases.state.reindexing') }}</UBadge>
            <KnowledgeBasesReindexBar :reindex="row.original.reindex" size="xs" :aria-label="`${t('knowledgeBases.state.reindexing')} ${row.original.name}`" />
          </div>
          <UBadge v-else-if="row.original.reindex" color="error" variant="subtle" :title="row.original.reindex.error ?? undefined">
            {{ t('knowledgeBases.state.reindexFailed') }}
          </UBadge>
          <UBadge v-else-if="row.original.warnings.length" color="warning" variant="subtle" :title="row.original.warnings.map(w => warningText(t, w, row.original.chunk_size, embedding.find(row.original.embedding_model_id))).join('\n')">
            {{ t('knowledgeBases.state.warnings') }}
          </UBadge>
          <UBadge v-else color="success" variant="subtle">{{ t('knowledgeBases.state.ready') }}</UBadge>
        </template>
      </UTable>
      <div class="flex border-t border-default bg-default px-3 py-2 text-xs text-toned">
        <span class="ms-auto">{{ t('knowledgeBases.total', { n: kbs.length }) }}</span>
      </div>
    </div>

    <UCard variant="outline" class="mt-6 max-w-[720px]">
      <template #header>
        <h2 class="text-base font-medium text-highlighted">{{ t('knowledgeBases.form.newTitle') }}</h2>
      </template>
      <UAlert
        v-if="!embedding.models.value.length"
        color="info"
        variant="subtle"
        icon="i-lucide-info"
        :description="t('knowledgeBases.form.noModels')"
        :actions="[{ label: t('nav.providers'), color: 'neutral', variant: 'outline', to: '/providers' }]"
        class="mb-5"
        role="status"
      />
      <UForm ref="form" novalidate :schema="schema" :state="state" class="grid grid-cols-1 gap-5 sm:grid-cols-2" @submit="create">
        <UFormField :label="t('knowledgeBases.fields.name')" name="name">
          <UInput ref="nameInput" v-model="state.name" autocomplete="off" :placeholder="t('knowledgeBases.form.namePlaceholder')" class="w-full" />
          <template #error="{ error }">
            {{ error }}
            <ULink v-if="duplicateId" :to="`/knowledge-bases/${duplicateId}`" raw class="link">{{ t('knowledgeBases.form.showExisting') }}</ULink>
          </template>
        </UFormField>
        <UFormField :label="t('knowledgeBases.fields.embeddingModel')" name="embedding_model_id" :help="t('knowledgeBases.form.modelHint')">
          <USelect v-model="state.embedding_model_id" :items="modelItems" class="w-full" />
        </UFormField>
        <UFormField :label="t('knowledgeBases.fields.description')" name="description" class="sm:col-span-2">
          <UInput v-model="state.description" autocomplete="off" class="w-full" />
        </UFormField>
        <UFormField
          :label="t('knowledgeBases.fields.chunkSize')"
          name="chunk_size"
          :help="model?.max_input_tokens ? t('knowledgeBases.form.modelLimit', { n: model.max_input_tokens }) : undefined"
        >
          <UInput v-model="state.chunk_size" type="number" min="1" max="32768" step="1" class="w-full" />
        </UFormField>
        <UFormField :label="t('knowledgeBases.fields.chunkOverlap')" name="chunk_overlap">
          <UInput v-model="state.chunk_overlap" type="number" min="0" step="1" class="w-full" />
        </UFormField>
        <UAlert
          v-if="exceedsLimit(state.chunk_size, model)"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="t('knowledgeBases.warnings.chunk_exceeds_model_limit', { size: state.chunk_size, max: model?.max_input_tokens })"
          class="sm:col-span-2"
          role="status"
        />
        <UFormField :label="t('knowledgeBases.fields.separator')" name="separator">
          <USelect v-model="state.separator" :items="separatorItems" class="w-full" />
        </UFormField>
        <UFormField :label="t('knowledgeBases.fields.scoreThreshold')" name="score_threshold" :help="t('knowledgeBases.form.thresholdHint')">
          <UInput v-model="state.score_threshold" type="number" min="0" max="1" step="0.01" class="w-full" />
        </UFormField>
        <UAlert
          v-if="upstream"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :title="t('knowledgeBases.form.probeFailed')"
          :description="upstream"
          class="sm:col-span-2"
          role="alert"
        />
        <div class="sm:col-span-2">
          <UButton type="submit" :disabled="!embedding.models.value.length" loading-auto>{{ t('knowledgeBases.form.create') }}</UButton>
        </div>
      </UForm>
    </UCard>
  </div>
</template>
