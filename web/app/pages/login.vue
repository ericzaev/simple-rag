<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent } from '@nuxt/ui'

definePageMeta({ layout: 'auth' })

const { t } = useI18n()
const api = useApi()
const user = useUser()
const showError = useApiErrors()

// First run (no User yet) shows the Admin setup form instead of login.
// null means the status could not be read: show a retry rather than guess.
const firstRun = ref<boolean | null>(null)
async function loadStatus() {
  try {
    const { data, error } = await api.GET('/api/setup')
    if (data) {
      firstRun.value = data.setup_required
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  firstRun.value = null
}
await loadStatus()
useHead({ title: () => (firstRun.value ? t('setup.title') : t('auth.title')) })

// Mirrors the Credentials schema in api/openapi.yaml; the server's 422 stays the authority.
const credentials = computed(() => z.object({
  email: z.string().trim().min(1, t('validation.required')).max(254, t('validation.too_long')).regex(/^[^@\s]+@[^@\s]+$/, t('validation.invalid_format')),
  password: z.string().min(1, t('validation.required')).min(12, t('validation.too_short')).max(256, t('validation.too_long')),
}))
const setupSchema = computed(() => credentials.value.extend({ confirm: z.string() })
  .refine(v => v.password === v.confirm, { path: ['confirm'], message: t('setup.mismatch') }))

const loginState = reactive({ email: '', password: '' })
const setupState = reactive({ email: '', password: '', confirm: '' })
const loginForm = useTemplateRef('loginForm')
const setupForm = useTemplateRef('setupForm')
const invalidCredentials = ref(false)

async function login(e: FormSubmitEvent<{ email: string, password: string }>) {
  invalidCredentials.value = false
  const { data, error } = await api.POST('/api/auth/login', { body: { email: e.data.email, password: e.data.password } })
  if (!data) {
    if (errorBody(error)?.code === 'invalid_credentials') invalidCredentials.value = true
    else showError(error, loginForm.value ?? undefined)
    return
  }
  user.value = data
  await navigateTo('/apps')
}

async function setup(e: FormSubmitEvent<{ email: string, password: string }>) {
  const { data, error } = await api.POST('/api/setup', { body: { email: e.data.email, password: e.data.password } })
  if (!data) {
    // Someone else finished setup first: fall back to login.
    if (errorBody(error)?.code === 'already_set_up') firstRun.value = false
    showError(error, setupForm.value ?? undefined)
    return
  }
  user.value = data
  await navigateTo('/apps')
}
</script>

<template>
  <UCard v-if="firstRun === null" class="w-full max-w-[420px]">
    <template #header>
      <h2 class="text-base font-medium text-highlighted">{{ t('auth.title') }}</h2>
    </template>
    <UAlert color="error" variant="subtle" icon="i-lucide-circle-alert" :description="t('setup.statusFailed')" role="alert" />
    <UButton class="mt-5" loading-auto @click="loadStatus">{{ t('common.retry') }}</UButton>
  </UCard>

  <UCard v-else-if="firstRun" class="w-full max-w-[420px]">
    <template #header>
      <h2 class="text-base font-medium text-highlighted">{{ t('setup.title') }}</h2>
    </template>
    <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('setup.notice')" role="status" />
    <UForm ref="setupForm" novalidate :schema="setupSchema" :state="setupState" class="mt-5 flex flex-col gap-5" @submit="setup">
      <UFormField :label="t('auth.email')" name="email">
        <UInput v-model="setupState.email" type="email" autocomplete="username" placeholder="admin@company.ru" class="w-full" />
      </UFormField>
      <UFormField :label="t('auth.password')" name="password" :help="t('setup.passwordHint')">
        <UInput v-model="setupState.password" type="password" autocomplete="new-password" class="w-full" />
      </UFormField>
      <UFormField :label="t('setup.confirm')" name="confirm">
        <UInput v-model="setupState.confirm" type="password" autocomplete="new-password" class="w-full" />
      </UFormField>
      <div>
        <UButton type="submit" loading-auto class="h-11 px-6">{{ t('setup.submit') }}</UButton>
      </div>
    </UForm>
  </UCard>

  <UCard v-else class="w-full max-w-[420px]">
    <template #header>
      <h2 class="text-base font-medium text-highlighted">{{ t('auth.title') }}</h2>
    </template>
    <UForm ref="loginForm" novalidate :schema="credentials" :state="loginState" class="flex flex-col gap-5" @submit="login">
      <UAlert v-if="invalidCredentials" color="error" variant="subtle" icon="i-lucide-circle-alert" :description="t('errors.invalid_credentials')" role="alert" />
      <UFormField :label="t('auth.email')" name="email">
        <UInput v-model="loginState.email" type="email" autocomplete="username" placeholder="name@company.ru" class="w-full" />
      </UFormField>
      <UFormField :label="t('auth.password')" name="password">
        <UInput v-model="loginState.password" type="password" autocomplete="current-password" class="w-full" />
      </UFormField>
      <div class="flex flex-wrap items-center gap-4">
        <UButton type="submit" loading-auto class="h-11 px-6">{{ t('auth.submit') }}</UButton>
        <span class="text-xs text-muted">{{ t('auth.noAccess') }}</span>
      </div>
    </UForm>
  </UCard>
</template>
