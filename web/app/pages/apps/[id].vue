<script setup lang="ts">
// An App: header, publish switch and tabs; each tab is a child route that gets the App as a prop.
definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const route = useRoute()
const id = route.params.id as string
const showError = useApiErrors()

const app = ref<App>()
const failure = ref<'not_found' | 'failed'>()
async function load() {
  failure.value = undefined
  try {
    const { data, error, response } = await api.GET('/api/apps/{id}', { params: { path: { id } } })
    if (data) {
      app.value = data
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
await load()
useHead({ title: () => app.value?.name ?? t('apps.title') })

const onLogs = computed(() => route.name === 'apps-id-logs')

// Members see only Published Apps; the badge and the button say which this one is.
async function setPublished(published: boolean) {
  try {
    const { data, error } = await api.PUT('/api/apps/{id}/published', { params: { path: { id } }, body: { published } })
    if (!data) return showError(error)
    app.value = data
    toast.add({ color: 'success', title: t(published ? 'apps.publishedToast' : 'apps.unpublishedToast', { name: data.name }) })
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
}

// The API Keys tab arrives with its ticket.
const tabs = computed(() => [
  { label: t('apps.tabs.settings'), to: `/apps/${id}` },
  { label: t('apps.tabs.logs'), to: `/apps/${id}/logs` },
  { label: t('apps.tabs.apiKeys') },
])
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="flex gap-1.5 text-xs text-muted">
      <ULink to="/apps" raw class="link">{{ t('apps.title') }}</ULink>
      <template v-if="app">
        <span aria-hidden="true">/</span>
        <ULink v-if="onLogs" :to="`/apps/${app.id}`" raw class="link">{{ app.name }}</ULink>
        <span v-else>{{ app.name }}</span>
        <template v-if="onLogs">
          <span aria-hidden="true">/</span>
          <span>{{ t('apps.tabs.logs') }}</span>
        </template>
      </template>
    </nav>

    <UAlert
      v-if="failure"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t(failure === 'not_found' ? 'apps.notFound' : 'apps.loadOneFailed')"
      :actions="failure === 'not_found'
        ? [{ label: t('apps.backToList'), color: 'neutral', variant: 'outline', to: '/apps' }]
        : [{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
      class="mt-6"
      role="alert"
    />

    <template v-if="app">
      <div class="mt-2 flex flex-wrap items-center gap-4">
        <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ app.name }}</h1>
        <UBadge :color="app.published ? 'success' : 'neutral'" variant="subtle">{{ t(app.published ? 'apps.status.published' : 'apps.status.draft') }}</UBadge>
        <div class="ms-auto flex flex-wrap gap-2">
          <UButton variant="outline" loading-auto @click="setPublished(!app.published)">
            {{ t(app.published ? 'apps.unpublish' : 'apps.publish') }}
          </UButton>
          <UButton v-if="!onLogs" type="submit" form="app-form">{{ t('apps.form.save') }}</UButton>
        </div>
      </div>

      <nav :aria-label="t('apps.tabs.label')" class="mt-4 flex flex-wrap gap-6 border-b border-default">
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
          <span v-else aria-disabled="true" :title="t('apps.tabs.soon')" class="flex h-11 cursor-not-allowed items-center px-0.5 text-muted opacity-60">
            {{ tab.label }}
          </span>
        </template>
      </nav>

      <NuxtPage :app="app" @saved="(a: App) => (app = a)" />
    </template>
  </div>
</template>
