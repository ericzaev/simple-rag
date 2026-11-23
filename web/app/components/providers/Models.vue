<script setup lang="ts">
import type { TableColumn } from '@nuxt/ui'

// The selected provider's Models: list, register, edit, delete.
const props = defineProps<{ provider: Provider, suggestions: string[] }>()
const emit = defineEmits<{ count: [n: number] }>()

const { t, locale } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()

const models = ref<Model[]>([])
const loadFailed = ref(false)
function setModels(list: Model[]) {
  models.value = list
  emit('count', list.length)
}

async function load() {
  // The selection can change while this is in flight: a late answer for another provider is dropped.
  const id = props.provider.id
  loadFailed.value = false
  let failed = true
  try {
    const { data, error } = await api.GET('/api/providers/{id}/models', { params: { path: { id } } })
    if (id !== props.provider.id) return
    if (data) {
      setModels(data.items)
      failed = false
    }
    else showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  if (failed && id === props.provider.id) loadFailed.value = true
}
watch(() => props.provider.id, () => {
  // Nothing of the previous provider stays on screen or open while the new list loads.
  models.value = []
  editing.value = undefined
  deleting.value = undefined
  load()
})

const columns = computed<TableColumn<Model>[]>(() => [
  { accessorKey: 'name', header: t('providers.models.fields.name') },
  { accessorKey: 'type', header: t('providers.models.fields.type') },
  { id: 'capabilities', header: t('providers.models.fields.capabilities') },
  { accessorKey: 'used_by', header: t('providers.models.fields.usedBy') },
  { id: 'actions', header: () => h('span', { class: 'sr-only' }, t('providers.fields.actions')) },
])

const num = (n: number) => n.toLocaleString(locale.value, { maximumFractionDigits: 1 })
function capabilities(m: Model) {
  if (m.type === 'chat') {
    return [m.structured_output && t('providers.models.cap.structuredOutput'), m.stream_usage && t('providers.models.cap.streamUsage')].filter((c): c is string => !!c)
  }
  if (m.type === 'embedding') return m.max_input_tokens ? [t('providers.models.cap.maxTokens', { n: num(m.max_input_tokens) })] : []
  return m.max_file_size_bytes ? [t('providers.models.cap.maxMb', { n: num(m.max_file_size_bytes / MB) })] : []
}

// Form modal: undefined closed, null registering, a Model editing.
const editing = ref<Model | null>()
const formOpen = computed({ get: () => editing.value !== undefined, set: (o) => { if (!o) editing.value = undefined } })
function saved(m: Model) {
  if (m.provider_id !== props.provider.id) return
  const i = models.value.findIndex(x => x.id === m.id)
  setModels(i === -1 ? [...models.value, m] : models.value.map(x => (x.id === m.id ? m : x)))
}

const deleting = ref<Model>()
const deleteOpen = computed({ get: () => !!deleting.value, set: (o) => { if (!o) deleting.value = undefined } })
load()
function deleted() {
  const name = deleting.value!.name
  setModels(models.value.filter(m => m.id !== deleting.value!.id))
  toast.add({ color: 'success', title: t('providers.models.delete.done', { name }) })
}
</script>

<template>
  <section class="flex min-w-0 flex-col gap-3">
    <h2 class="mt-2 text-base font-medium text-highlighted">{{ t('providers.models.title', { name: provider.name }) }}</h2>
    <UAlert
      v-if="loadFailed"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="t('providers.models.loadFailed')"
      :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
      role="alert"
    />
    <div v-else class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
      <UTable
        :data="models"
        :columns="columns"
        :ui="{ th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-1 text-[13px] text-default' }"
      >
        <template #empty>
          <div class="flex flex-col items-center gap-3 py-6">
            <span class="text-muted">{{ t('providers.models.empty') }}</span>
            <UButton icon="i-lucide-plus" @click="editing = null">{{ t('providers.models.add') }}</UButton>
          </div>
        </template>
        <template #type-cell="{ row }">
          <UBadge v-bind="modelTypeBadge[row.original.type]">{{ t(`providers.models.type.${row.original.type}`) }}</UBadge>
        </template>
        <template #capabilities-cell="{ row }">
          <div class="flex flex-wrap gap-1.5">
            <span v-for="c in capabilities(row.original)" :key="c" class="whitespace-nowrap rounded-md border border-default px-1.5 text-[11px] text-toned">{{ c }}</span>
          </div>
        </template>
        <template #used_by-cell="{ row }">
          <span v-if="row.original.used_by.length">{{ row.original.used_by.map(u => u.name).join(', ') }}</span>
          <span v-else class="text-muted">—</span>
        </template>
        <template #actions-cell="{ row }">
          <div class="flex justify-end">
            <UButton
              icon="i-lucide-pencil"
              color="neutral"
              variant="ghost"
              class="size-11 px-0 text-muted"
              :aria-label="t('providers.editAction', { name: row.original.name })"
              @click="editing = row.original"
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
      <div class="flex flex-wrap items-center gap-4 border-t border-default bg-default px-3 py-2 text-xs text-toned">
        <span>{{ t('providers.models.footer', { name: provider.name }) }}</span>
        <UButton variant="ghost" icon="i-lucide-plus" class="ms-auto h-8" @click="editing = null">{{ t('providers.models.add') }}</UButton>
      </div>
    </div>

    <ProvidersModelForm
      v-if="editing !== undefined"
      :key="editing?.id ?? 'new'"
      v-model:open="formOpen"
      :provider-id="provider.id"
      :model="editing ?? undefined"
      :suggestions="suggestions.filter(s => !models.some(m => m.name === s))"
      @saved="saved"
      @show-existing="id => (editing = models.find(m => m.id === id))"
    />
    <ProvidersDeleteConfirm
      v-if="deleting"
      v-model:open="deleteOpen"
      :title="t('providers.models.delete.title', { name: deleting.name })"
      :description="t('providers.models.delete.body', { provider: provider.name })"
      :remove="() => api.DELETE('/api/models/{id}', { params: { path: { id: deleting!.id } } })"
      @deleted="deleted"
    />
  </section>
</template>
