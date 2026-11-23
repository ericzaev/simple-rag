<script setup lang="ts">
// A Knowledge Base: header and tabs; each tab is a child route that gets the Knowledge Base as a prop.
definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
const route = useRoute()
const id = route.params.id as string
const showError = useApiErrors()
const embedding = useModels('embedding')

const kb = ref<KnowledgeBase>()
const failure = ref<'not_found' | 'failed'>()
async function load() {
  failure.value = undefined
  try {
    const { data, error, response } = await api.GET('/api/knowledge-bases/{id}', { params: { path: { id } } })
    if (data) {
      kb.value = data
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
await Promise.all([load(), embedding.load()])
useHead({ title: () => kb.value?.name ?? t('knowledgeBases.title') })

const model = computed(() => kb.value && embedding.find(kb.value.embedding_model_id))

// A running re-index: poll the Knowledge Base until the server switches it (reindex null) or fails it.
const toast = useToast()
usePoll(() => kb.value?.reindex?.status === 'running', async () => {
  const { data, response } = await api.GET('/api/knowledge-bases/{id}', { params: { path: { id } } })
  // Deleted meanwhile: same as opening a missing Knowledge Base, and the poll stops with it.
  if (response.status === 404) {
    kb.value = undefined
    failure.value = 'not_found'
    return
  }
  if (!data) return
  if (!data.reindex) toast.add({ color: 'success', title: t('knowledgeBases.reindex.switched', { model: embedding.label(embedding.find(data.embedding_model_id)) }) })
  kb.value = data
})
const onSettings = computed(() => route.name === 'knowledge-bases-id-settings')
// The breadcrumb names the tab when it isn't Documents.
const subTab = computed(() => ({
  'knowledge-bases-id-settings': t('knowledgeBases.tabs.settings'),
  'knowledge-bases-id-metadata-fields': t('knowledgeBases.tabs.metadataFields'),
} as Record<string, string>)[String(route.name)])

// The other tabs arrive with their tickets.
const tabs = computed(() => [
  { label: t('knowledgeBases.tabs.documents'), to: `/knowledge-bases/${id}` },
  { label: t('knowledgeBases.tabs.metadataFields'), to: `/knowledge-bases/${id}/metadata-fields` },
  { label: t('knowledgeBases.tabs.settings'), to: `/knowledge-bases/${id}/settings` },
  { label: t('knowledgeBases.tabs.apiKeys') },
])
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="flex gap-1.5 text-xs text-muted">
      <ULink to="/knowledge-bases" raw class="link">{{ t('knowledgeBases.title') }}</ULink>
      <template v-if="kb">
        <span aria-hidden="true">/</span>
        <ULink v-if="subTab" :to="`/knowledge-bases/${kb.id}`" raw class="link">{{ kb.name }}</ULink>
        <span v-else>{{ kb.name }}</span>
        <template v-if="subTab">
          <span aria-hidden="true">/</span>
          <span>{{ subTab }}</span>
        </template>
      </template>
    </nav>

    <UAlert
      v-if="failure"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t(failure === 'not_found' ? 'knowledgeBases.notFound' : 'knowledgeBases.loadOneFailed')"
      :actions="failure === 'not_found'
        ? [{ label: t('knowledgeBases.backToList'), color: 'neutral', variant: 'outline', to: '/knowledge-bases' }]
        : [{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
      class="mt-6"
      role="alert"
    />

    <template v-if="kb">
      <div class="mt-2 flex flex-wrap items-baseline gap-4">
        <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ kb.name }}</h1>
        <span class="text-[13px] text-muted">{{ t('knowledgeBases.subtitle', { model: model?.name ?? '—', threshold: kb.score_threshold }) }}</span>
      </div>

      <nav :aria-label="t('knowledgeBases.tabs.label')" class="mt-4 flex flex-wrap gap-6 border-b border-default">
        <template v-for="tab in tabs" :key="tab.label">
          <ULink
            v-if="tab.to"
            :to="tab.to"
            exact
            raw
            class="flex h-11 items-center px-0.5"
            active-class="tab-active"
            inactive-class="tab-inactive"
          >
            {{ tab.label }}
          </ULink>
          <span v-else aria-disabled="true" :title="t('knowledgeBases.tabs.soon')" class="flex h-11 cursor-not-allowed items-center px-0.5 text-muted opacity-60">
            {{ tab.label }}
          </span>
        </template>
      </nav>

      <UAlert
        v-if="kb.warnings.length && !onSettings"
        color="warning"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :description="kb.warnings.map(w => warningText(t, w, kb!.chunk_size, model)).join(' ')"
        :actions="[{ label: t('knowledgeBases.showSettings'), color: 'warning', variant: 'link', to: `/knowledge-bases/${kb.id}/settings` }]"
        orientation="horizontal"
        class="mt-5"
        role="status"
      />

      <NuxtPage :knowledge-base="kb" :model="model" :model-label="embedding.label(model)" @saved="(k: KnowledgeBase) => (kb = k)" />
    </template>
  </div>
</template>
