<script setup lang="ts">
// An App: settings on the left, Preview on the right (Main mockup).
definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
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

// The other tabs arrive with their tickets.
const tabs = computed(() => [t('apps.tabs.logs'), t('apps.tabs.apiKeys')])
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="flex gap-1.5 text-xs text-muted">
      <ULink to="/apps" raw class="link">{{ t('apps.title') }}</ULink>
      <template v-if="app">
        <span aria-hidden="true">/</span>
        <span>{{ app.name }}</span>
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
        <UButton type="submit" form="app-form" class="ms-auto">{{ t('apps.form.save') }}</UButton>
      </div>

      <nav :aria-label="t('apps.tabs.label')" class="mt-4 flex flex-wrap gap-6 border-b border-default">
        <span class="tab-active flex h-11 items-center px-0.5" aria-current="page">{{ t('apps.tabs.settings') }}</span>
        <span v-for="tab in tabs" :key="tab" aria-disabled="true" :title="t('apps.tabs.soon')" class="flex h-11 cursor-not-allowed items-center px-0.5 text-muted opacity-60">
          {{ tab }}
        </span>
      </nav>

      <div class="mt-6 flex flex-wrap items-start gap-6">
        <AppsForm :app="app" class="flex-[1_1_520px]" @saved="(a: App) => (app = a)" />
        <AppsPreview :app-id="app.id" class="flex-[1_1_440px]" />
      </div>
    </template>
  </div>
</template>
