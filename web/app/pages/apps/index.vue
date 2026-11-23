<script setup lang="ts">
definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
const showError = useApiErrors()
useHead({ title: () => t('apps.title') })

const chat = useModels('chat')
const apps = ref<App[]>([])
const kbs = ref<KnowledgeBase[]>([])
const loadFailed = ref(false)
async function load() {
  loadFailed.value = false
  try {
    const [a, k] = await Promise.all([api.GET('/api/apps'), api.GET('/api/knowledge-bases')])
    kbs.value = k.data?.items ?? []
    if (a.data) {
      apps.value = a.data.items
      return
    }
    showError(a.error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  loadFailed.value = true
}
await Promise.all([load(), chat.load()])

const kbName = (id: string) => kbs.value.find(k => k.id === id)?.name ?? '—'
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="text-xs text-muted">{{ t('nav.admin') }}</nav>
    <div class="mt-2 flex flex-wrap items-center gap-4">
      <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ t('apps.title') }}</h1>
      <UButton icon="i-lucide-plus" to="/apps/new" class="ms-auto">{{ t('apps.add') }}</UButton>
    </div>
    <p class="mt-2 text-[13px] text-muted">{{ t('apps.subtitle') }}</p>

    <UAlert
      v-if="loadFailed"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t('apps.loadFailed')"
      :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
      class="mt-6"
      role="alert"
    />
    <UEmpty
      v-else-if="!apps.length"
      variant="outline"
      icon="i-lucide-layout-grid"
      :title="t('apps.empty.title')"
      :description="t('apps.empty.description')"
      :actions="[{ label: t('apps.empty.action'), icon: 'i-lucide-plus', to: '/apps/new' }]"
      class="mt-6"
    />
    <div v-else class="mt-6 grid grid-cols-[repeat(auto-fill,minmax(min(340px,100%),1fr))] gap-6">
      <UCard v-for="app in apps" :key="app.id" variant="outline" :ui="{ root: 'flex flex-col', body: 'flex-1', footer: 'flex gap-2 px-3 py-2 sm:px-3' }">
        <template #header>
          <h2 class="text-lg font-normal text-highlighted">{{ app.name }}</h2>
          <UBadge :color="app.published ? 'success' : 'neutral'" variant="subtle" class="ms-auto">{{ t(app.published ? 'apps.status.published' : 'apps.status.draft') }}</UBadge>
        </template>
        <p v-if="app.description" class="mb-4 text-[13px] text-toned">{{ app.description }}</p>
        <dl class="grid grid-cols-[130px_minmax(0,1fr)] text-[13px]">
          <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('apps.fields.chatModel') }}</dt>
          <dd class="min-w-0 border-t border-default px-3.5 py-2">{{ chat.label(chat.find(app.chat_model_id)) }}</dd>
          <dt class="border-t border-default px-3.5 py-2 font-medium text-toned">{{ t('apps.fields.knowledgeBases') }}</dt>
          <dd class="min-w-0 border-t border-default px-3.5 py-2">
            <div v-if="app.knowledge_base_ids.length" class="flex flex-wrap gap-1.5">
              <UBadge v-for="id in app.knowledge_base_ids" :key="id" color="info" variant="subtle">{{ kbName(id) }}</UBadge>
            </div>
            <span v-else class="text-muted">{{ t('apps.noKnowledgeBases') }}</span>
          </dd>
        </dl>
        <template #footer>
          <UButton variant="link" :to="`/apps/${app.id}`">{{ t('apps.open') }}</UButton>
          <UButton variant="link" :to="`/apps/${app.id}/logs`">{{ t('apps.tabs.logs') }}</UButton>
        </template>
      </UCard>
    </div>
  </div>
</template>
