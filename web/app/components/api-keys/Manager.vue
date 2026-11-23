<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent, TableColumn } from '@nuxt/ui'

// ApiKeys mockup: the keys of one scope (a Knowledge Base now, an App later), a "Новый ключ" card, and the
// new secret shown once (uiux skill, Secrets). The page passes how to list and create; revoking is the same
// for every scope. Slots: `example` (request example card), `aside` (note under the create card).
const props = defineProps<{
  list: () => Promise<{ data?: ApiKeyList, error?: unknown }>
  create: (body: NewApiKey) => Promise<{ data?: CreatedApiKey, error?: unknown }>
  hint: string
}>()

const { t } = useI18n()
const api = useApi()
const toast = useToast()
const showError = useApiErrors()
const when = useWhen()

const keys = ref<ApiKey[]>([])
const loadFailed = ref(false)
async function load() {
  loadFailed.value = false
  try {
    const { data, error } = await props.list()
    if (data) return (keys.value = data.items)
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  loadFailed.value = true
}
await load()

const columns = computed<TableColumn<ApiKey>[]>(() => [
  { accessorKey: 'name', header: t('apiKeys.fields.name') },
  { accessorKey: 'mask', header: t('apiKeys.fields.mask') },
  { accessorKey: 'created_at', header: t('apiKeys.fields.created') },
  { id: 'actions', header: () => h('span', { class: 'sr-only' }, t('common.actions')) },
])
const tableUi = { th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-2 text-[13px] text-default' }

// Mirrors NewApiKey; the server's 422 is still shown under the field.
const schema = computed(() => z.object({
  name: z.string().trim().min(1, t('validation.required')).max(200, t('validation.too_long')),
}))
const state = reactive({ name: '' })
const form = useTemplateRef('form')
const nameInput = useTemplateRef('nameInput')

// The secret lives only in this component's state: gone on leaving the page or closing the alert.
const created = ref<CreatedApiKey | null>(null)
async function submit(e: FormSubmitEvent<z.output<typeof schema.value>>) {
  const { data, error } = await props.create({ name: e.data.name })
  if (!data) return showError(error, form.value ?? undefined)
  created.value = data
  keys.value = [...keys.value, data.api_key]
  state.name = ''
}

const secretInput = useTemplateRef('secretInput')
async function copy() {
  try {
    await navigator.clipboard.writeText(created.value!.secret)
    toast.add({ color: 'success', title: t('apiKeys.copied') })
  }
  catch {
    // No clipboard API outside a secure context (plain http on a LAN): select the text for Ctrl+C.
    secretInput.value?.inputRef?.select()
    toast.add({ color: 'warning', title: t('apiKeys.copyManually') })
  }
}

// uiux skill, Destructive actions: the dialog names the key and that integrations using it stop at once.
// `revoking` outlives the dialog's close animation, so its title doesn't blank out.
const revoking = ref<ApiKey>()
const revokeOpen = ref(false)
async function revoke() {
  const key = revoking.value!
  const { error } = await api.DELETE('/api/api-keys/{id}', { params: { path: { id: key.id } } })
  if (error) return showError(error)
  // 204 has no body: the row stays, revoked now (the next list read brings the server's time).
  keys.value = keys.value.map(k => (k.id === key.id ? { ...k, revoked_at: k.revoked_at ?? new Date().toISOString() } : k))
  if (created.value?.api_key.id === key.id) created.value = null
  toast.add({ color: 'success', title: t('apiKeys.revoked', { name: key.name }) })
  revokeOpen.value = false
}
</script>

<template>
  <div class="mt-6 flex flex-wrap items-start gap-6">
    <div class="flex min-w-0 flex-[999_1_600px] flex-col gap-6">
      <div v-if="created" class="flex flex-col gap-3">
        <UAlert
          color="success"
          variant="subtle"
          icon="i-lucide-check"
          :title="t('apiKeys.created', { name: created.api_key.name })"
          :description="t('apiKeys.once')"
          close
          role="status"
          @update:open="created = null"
        />
        <div class="flex items-center gap-2">
          <UInput
            ref="secretInput"
            :model-value="created.secret"
            readonly
            :aria-label="t('apiKeys.secret')"
            spellcheck="false"
            class="min-w-0 flex-1"
            :ui="{ base: 'font-mono' }"
            @focus="($event.target as HTMLInputElement).select()"
          />
          <UButton icon="i-lucide-copy" variant="outline" @click="copy">{{ t('apiKeys.copy') }}</UButton>
        </div>
      </div>

      <UAlert
        v-if="loadFailed"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :description="t('apiKeys.loadFailed')"
        :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
        role="alert"
      />
      <div v-else class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
        <UTable :data="keys" :columns="columns" :ui="tableUi">
          <template #empty>
            <div class="flex flex-col items-center gap-3 py-6">
              <span class="text-muted">{{ t('apiKeys.empty') }}</span>
              <UButton icon="i-lucide-plus" @click="nameInput?.inputRef?.focus()">{{ t('apiKeys.create') }}</UButton>
            </div>
          </template>
          <template #name-cell="{ row }">
            <span class="font-medium" :class="{ 'text-muted': row.original.revoked_at }">{{ row.original.name }}</span>
          </template>
          <template #mask-cell="{ row }">
            <code class="rounded-md bg-quiet-bg px-1.5 py-0.5 font-mono text-xs">{{ row.original.mask }}</code>
          </template>
          <template #created_at-cell="{ row }">{{ when(row.original.created_at) }}</template>
          <template #actions-cell="{ row }">
            <div class="flex items-center justify-end gap-2">
              <template v-if="row.original.revoked_at">
                <UBadge color="neutral" variant="outline">{{ t('apiKeys.revokedBadge') }}</UBadge>
                <span class="text-xs text-muted">{{ when(row.original.revoked_at) }}</span>
              </template>
              <UButton v-else color="error" variant="outline" @click="revoking = row.original; revokeOpen = true">{{ t('apiKeys.revoke') }}</UButton>
            </div>
          </template>
        </UTable>
      </div>

      <slot name="example" />
    </div>

    <div class="flex min-w-0 flex-[1_1_340px] flex-col gap-6">
      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('apiKeys.new') }}</h2>
        </template>
        <UForm ref="form" novalidate :schema="schema" :state="state" class="flex flex-col gap-5" @submit="submit">
          <UFormField :label="t('apiKeys.fields.name')" name="name">
            <UInput ref="nameInput" v-model="state.name" autocomplete="off" :placeholder="t('apiKeys.namePlaceholder')" class="w-full" />
          </UFormField>
          <p class="text-xs text-muted">{{ hint }}</p>
          <div>
            <UButton type="submit" icon="i-lucide-plus" loading-auto>{{ t('apiKeys.create') }}</UButton>
          </div>
        </UForm>
      </UCard>
      <slot name="aside" />
    </div>

    <UModal
      v-model:open="revokeOpen"
      :title="t('apiKeys.revokeTitle', { name: revoking?.name })"
      :description="t('apiKeys.revokeDescription')"
    >
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <UButton color="neutral" variant="outline" @click="revokeOpen = false">{{ t('common.cancel') }}</UButton>
          <UButton color="error" loading-auto @click="revoke">{{ t('apiKeys.revoke') }}</UButton>
        </div>
      </template>
    </UModal>
  </div>
</template>
