<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'

definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()
useHead({ title: () => t('providers.title') })

const providers = ref<Provider[]>([])
const loadFailed = ref(false)
async function load() {
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/providers')
    if (data) {
      providers.value = data.items
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  loadFailed.value = true
}
await load()

// Status comes from a test run on demand ("Проверить"), never polled. Keyed by provider id.
const tests = ref<Record<string, ConnectionTestResult>>({})
async function check(p: Provider) {
  const { data, error } = await api.POST('/api/providers/{id}/test-connection', { params: { path: { id: p.id } } })
  if (data) tests.value[p.id] = data
  else showError(error)
}
const failed = computed(() => providers.value.filter(p => tests.value[p.id]?.ok === false))

// The selected row's Models show below the table.
const selectedId = ref(providers.value[0]?.id)
const selected = computed(() => providers.value.find(p => p.id === selectedId.value))

// The form on the right: new provider, or the one being edited.
const editingId = ref<string>()
const editing = computed(() => providers.value.find(p => p.id === editingId.value))
function edit(id: string) {
  editingId.value = id
  selectedId.value = id
}

function saved(p: Provider, test: ConnectionTestResult | null, keyChanged: boolean) {
  const old = providers.value.find(x => x.id === p.id)
  if (old) {
    // A new URL or key (set or cleared; short keys all mask to "…") makes the last row test meaningless.
    if (test) tests.value[p.id] = test
    else if (keyChanged || old.base_url !== p.base_url) delete tests.value[p.id]
    Object.assign(old, p)
    return
  }
  providers.value.push(p)
  if (test) tests.value[p.id] = test
  selectedId.value = p.id
}

const columns = computed<TableColumn<Provider>[]>(() => [
  { accessorKey: 'name', header: t('providers.fields.name') },
  { accessorKey: 'base_url', header: t('providers.fields.baseUrl') },
  { accessorKey: 'api_key_mask', header: t('providers.fields.apiKey') },
  { accessorKey: 'model_count', header: () => h('span', { class: 'block text-right' }, t('providers.fields.modelCount')), meta: { class: { td: 'text-right tabular-nums' } } },
  { id: 'status', header: t('providers.fields.status') },
  { id: 'actions', header: () => h('span', { class: 'sr-only' }, t('providers.fields.actions')) },
])

const deleting = ref<Provider>()
const deleteOpen = computed({ get: () => !!deleting.value, set: (o) => { if (!o) deleting.value = undefined } })
function deleted() {
  const p = deleting.value!
  providers.value = providers.value.filter(x => x.id !== p.id)
  delete tests.value[p.id]
  if (selectedId.value === p.id) selectedId.value = providers.value[0]?.id
  if (editingId.value === p.id) editingId.value = undefined
  toast.add({ color: 'success', title: t('providers.delete.done', { name: p.name }) })
}

const nameInput = () => document.querySelector<HTMLInputElement>('#provider-form input')?.focus()
function newProvider() {
  editingId.value = undefined
  nextTick(nameInput)
}
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="text-xs text-muted">{{ t('nav.admin') }}</nav>
    <div class="mt-2 flex flex-wrap items-center gap-4">
      <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ t('providers.title') }}</h1>
      <UButton icon="i-lucide-plus" class="ms-auto" @click="newProvider">{{ t('providers.add') }}</UButton>
    </div>

    <div class="mt-6 flex flex-wrap items-start gap-6">
      <div class="flex min-w-0 flex-[999_1_640px] flex-col gap-6">
        <UAlert
          v-if="loadFailed"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :description="t('providers.loadFailed')"
          :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
          role="alert"
        />
        <div v-else class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
          <UTable
            :data="providers"
            :columns="columns"
            :meta="{ class: { tr: row => (row.original.id === selectedId ? 'bg-clarity-50/40' : '') } }"
            :ui="{ th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-1 text-[13px] text-default', tr: 'data-[selectable=true]:cursor-pointer' }"
            @select="(_, row) => (selectedId = row.original.id)"
          >
            <template #empty>
              <div class="flex flex-col items-center gap-3 py-6">
                <span class="text-muted">{{ t('providers.empty') }}</span>
                <span class="text-xs text-muted">{{ t('providers.emptyHint') }}</span>
                <UButton icon="i-lucide-plus" @click="newProvider">{{ t('providers.emptyAction') }}</UButton>
              </div>
            </template>
            <template #name-cell="{ row }">
              <span class="font-medium">{{ row.original.name }}</span>
            </template>
            <template #base_url-cell="{ row }">
              <code class="rounded-md bg-quiet-bg px-1.5 py-0.5 font-mono text-xs">{{ row.original.base_url }}</code>
            </template>
            <template #api_key_mask-cell="{ row }">
              <code v-if="row.original.api_key_mask" class="rounded-md bg-quiet-bg px-1.5 py-0.5 font-mono text-xs">{{ row.original.api_key_mask }}</code>
              <span v-else class="text-muted">{{ t('providers.noKey') }}</span>
            </template>
            <template #status-cell="{ row }">
              <div class="flex items-center gap-1">
                <template v-if="tests[row.original.id]">
                  <UBadge v-if="tests[row.original.id]!.ok" color="success" variant="subtle">{{ t('providers.status.ok') }}</UBadge>
                  <UBadge v-else color="error" variant="subtle">{{ t('providers.status.failed') }}</UBadge>
                </template>
                <UButton
                  variant="ghost"
                  class="h-8 px-2"
                  :icon="tests[row.original.id] ? 'i-lucide-refresh-cw' : undefined"
                  :label="tests[row.original.id] ? undefined : t('providers.check')"
                  :aria-label="t('providers.checkAction', { name: row.original.name })"
                  loading-auto
                  @click="check(row.original)"
                />
              </div>
            </template>
            <template #actions-cell="{ row }">
              <div class="flex items-center justify-end">
                <UButton
                  icon="i-lucide-pencil"
                  color="neutral"
                  variant="ghost"
                  class="size-11 px-0 text-muted"
                  :aria-label="t('providers.editAction', { name: row.original.name })"
                  @click="edit(row.original.id)"
                />
                <UButton
                  icon="i-lucide-trash-2"
                  color="neutral"
                  variant="ghost"
                  class="size-11 px-0 text-muted"
                  :aria-label="t('providers.deleteAction', { name: row.original.name })"
                  @click="deleting = row.original"
                />
              </div>
            </template>
          </UTable>
        </div>

        <ProvidersModels
          v-if="selected"
          :provider="selected"
          :suggestions="tests[selected.id]?.models ?? []"
          @count="n => (selected!.model_count = n)"
        />

        <UAlert
          v-for="p in failed"
          :key="p.id"
          color="error"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="t('providers.checkFailed', { name: p.name, url: p.base_url, reason: testReason(tests[p.id]!) })"
          :actions="[{ label: t('providers.check'), color: 'error', variant: 'link', loadingAuto: true, onClick: () => check(p) }]"
          orientation="horizontal"
          role="status"
        />
      </div>

      <div class="flex min-w-0 flex-[1_1_360px] flex-col gap-6">
        <ProvidersForm
          id="provider-form"
          :key="editingId ?? 'new'"
          :provider="editing"
          @saved="saved"
          @tested="(id, r) => (tests[id] = r)"
          @show-existing="edit"
          @cancel="editingId = undefined"
        />
        <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('providers.ollamaHint')" role="status" />
      </div>
    </div>

    <ProvidersDeleteConfirm
      v-if="deleting"
      v-model:open="deleteOpen"
      :title="t('providers.delete.title', { name: deleting.name })"
      :description="t('providers.delete.body', { n: deleting.model_count })"
      :remove="() => api.DELETE('/api/providers/{id}', { params: { path: { id: deleting!.id } } })"
      @deleted="deleted"
    />
  </div>
</template>
