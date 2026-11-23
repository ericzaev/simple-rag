<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent, TableColumn } from '@nuxt/ui'
import type { components } from '~/types/api'

definePageMeta({ layout: 'admin' })

const { t } = useI18n()
const api = useApi()
const me = useUser()
const toast = useToast()
const showError = useApiErrors()
const when = useWhen()
const roles = useRoleItems()
useHead({ title: () => t('users.title') })

// The list, oldest first, one cursor page at a time.
const users = ref<User[]>([])
const nextCursor = ref<string>()
const loadFailed = ref(false)
async function load(cursor?: string) {
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/users', { params: { query: { cursor } } })
    if (data) {
      users.value = cursor ? [...users.value, ...data.items] : data.items
      nextCursor.value = data.next_cursor
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  if (!cursor) loadFailed.value = true
}
await load()

const columns = computed<TableColumn<User>[]>(() => [
  { accessorKey: 'email', header: t('auth.email') },
  { accessorKey: 'role', header: t('users.fields.role') },
  { accessorKey: 'status', header: t('users.fields.status') },
  { accessorKey: 'last_login_at', header: t('users.fields.lastLogin') },
  { id: 'actions', header: () => h('span', { class: 'sr-only' }, t('users.fields.actions')) },
])

// Edit slideover, keyed by id so it follows the row after every save.
const editingId = ref<string | null>(null)
const editing = computed(() => users.value.find(u => u.id === editingId.value))
const editOpen = computed({ get: () => !!editingId.value, set: (o) => { if (!o) editingId.value = null } })

async function saved(u: User) {
  users.value = users.value.map(x => (x.id === u.id ? u : x))
  if (u.id !== me.value?.id) return
  // Deactivating yourself ends your session; demoting yourself ends your admin access.
  if (u.status === 'deactivated') {
    me.value = null
    return navigateTo('/login')
  }
  me.value = u
  if (u.role !== 'admin') return navigateTo('/chat')
}

// Create or invite: an empty password means invite. Mirrors NewUser in api/openapi.yaml.
const schema = computed(() => z.object({
  email: z.string().trim().min(1, t('validation.required')).max(254, t('validation.too_long')).regex(/^[^@\s]+@[^@\s]+$/, t('validation.invalid_format')),
  role: z.enum(['admin', 'member']),
  password: z.string().max(256, t('validation.too_long')).refine(v => v === '' || v.length >= 12, t('validation.too_short')),
}))
type NewUserState = z.output<typeof schema.value>
const state = reactive<NewUserState>({ email: '', role: 'member', password: '' })
const form = useTemplateRef('form')
const emailInput = useTemplateRef('emailInput')
const created = ref<{ email: string, invite: components['schemas']['Invite'] } | null>(null)
const duplicateId = ref<string>()
const duplicate = computed(() => users.value.find(u => u.id === duplicateId.value))
watch(() => state.email, () => (duplicateId.value = undefined))

async function create(e: FormSubmitEvent<NewUserState>) {
  duplicateId.value = undefined
  const { data, error } = await api.POST('/api/users', {
    body: { email: e.data.email, role: e.data.role, password: e.data.password || undefined },
  })
  if (!data) {
    const body = errorBody(error)
    if (body?.code === 'email_taken') {
      form.value?.setErrors([{ name: 'email', message: t('errors.email_taken') }])
      duplicateId.value = body.existing_id
    }
    else showError(error, form.value ?? undefined)
    return
  }
  if (!nextCursor.value) users.value.push(data.user)
  created.value = data.invite ? { email: data.user.email, invite: data.invite } : null
  if (!data.invite) toast.add({ color: 'success', title: t('users.create.created', { email: data.user.email }) })
  Object.assign(state, { email: '', password: '' })
}
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="text-xs text-muted">{{ t('nav.admin') }}</nav>
    <h1 class="mt-2 text-[32px] font-light leading-[1.3] text-highlighted">{{ t('users.title') }}</h1>

    <div class="mt-6 flex flex-wrap items-start gap-6">
      <div class="flex min-w-0 flex-[999_1_620px] flex-col gap-6">
        <UAlert
          v-if="loadFailed"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :description="t('users.loadFailed')"
          :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: () => load() }]"
          role="alert"
        />
        <div v-else class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
          <UTable
            :data="users"
            :columns="columns"
            :ui="{ th: 'bg-default py-2.5 text-xs font-semibold text-toned', td: 'py-1 text-[13px] text-default' }"
          >
            <template #empty>
              <div class="flex flex-col items-center gap-3 py-6">
                <span class="text-muted">{{ t('users.empty') }}</span>
                <UButton icon="i-lucide-user-plus" @click="emailInput?.inputRef?.focus()">{{ t('users.emptyAction') }}</UButton>
              </div>
            </template>
            <template #email-cell="{ row }">
              <span :class="{ 'text-muted': row.original.status === 'deactivated' }">{{ row.original.email }}</span>
            </template>
            <template #role-cell="{ row }">
              <UBadge v-bind="roleBadge[row.original.role]">{{ t(`users.role.${row.original.role}`) }}</UBadge>
            </template>
            <template #status-cell="{ row }">
              <UBadge v-bind="statusBadge[row.original.status]">{{ t(`users.status.${row.original.status}`) }}</UBadge>
            </template>
            <template #last_login_at-cell="{ row }">
              <span v-if="row.original.last_login_at" :class="{ 'text-muted': row.original.status === 'deactivated' }">{{ when(row.original.last_login_at) }}</span>
              <span v-else class="text-muted">—</span>
            </template>
            <template #actions-cell="{ row }">
              <UButton
                icon="i-lucide-pencil"
                color="neutral"
                variant="ghost"
                class="size-11 px-0 text-muted"
                :aria-label="t('users.edit.action', { email: row.original.email })"
                @click="editingId = row.original.id"
              />
            </template>
          </UTable>
          <div class="flex flex-wrap items-center gap-4 border-t border-default bg-default px-3 py-2 text-xs text-toned">
            <UButton v-if="nextCursor" variant="ghost" loading-auto @click="load(nextCursor)">{{ t('common.loadMore') }}</UButton>
            <span class="ms-auto">{{ t('users.shown', { n: users.length }) }}</span>
          </div>
        </div>

        <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('users.rules')" role="status" />
      </div>

      <UCard variant="outline" class="min-w-0 flex-[1_1_340px]">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('users.create.title') }}</h2>
        </template>
        <UsersInviteLink v-if="created" :invite="created.invite" :email="created.email" class="mb-6" />
        <UForm ref="form" novalidate :schema="schema" :state="state" class="flex flex-col gap-[18px]" @submit="create">
          <UFormField :label="t('auth.email')" name="email">
            <UInput ref="emailInput" v-model="state.email" type="email" autocomplete="off" placeholder="name@company.ru" class="w-full" />
          </UFormField>
          <UButton v-if="duplicate" variant="link" class="-mt-3 h-auto self-start px-0" @click="editingId = duplicate.id">
            {{ t('users.create.showExisting') }}
          </UButton>
          <URadioGroup v-model="state.role" :legend="t('users.fields.role')" :items="roles" name="role" />
          <UFormField :label="t('users.fields.initialPassword')" name="password" :help="t('users.create.passwordHint')">
            <UInput v-model="state.password" type="password" autocomplete="new-password" class="w-full" />
          </UFormField>
          <div>
            <UButton type="submit" loading-auto>{{ state.password ? t('users.create.submitCreate') : t('users.create.submitInvite') }}</UButton>
          </div>
        </UForm>
      </UCard>
    </div>

    <UsersEditSlideover v-if="editing" v-model:open="editOpen" :user="editing" @saved="saved" />
  </div>
</template>
