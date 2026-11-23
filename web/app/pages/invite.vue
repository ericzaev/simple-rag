<script setup lang="ts">
import { z } from 'zod'
import type { FormSubmitEvent } from '@nuxt/ui'

definePageMeta({ layout: 'auth' })

const { t } = useI18n()
const api = useApi()
const user = useUser()
const showError = useApiErrors()
useHead({ title: () => t('invite.title') })

// The token sits in the fragment (/invite#<token>) so it never reaches the server's logs.
const token = location.hash.slice(1)
type Problem = 'invite_invalid' | 'invite_used' | 'invite_expired'
const problem = ref<Problem | null>(token ? null : 'invite_invalid')

const schema = computed(() => z.object({
  password: z.string().min(1, t('validation.required')).min(12, t('validation.too_short')).max(256, t('validation.too_long')),
  confirm: z.string(),
}).refine(v => v.password === v.confirm, { path: ['confirm'], message: t('setup.mismatch') }))
const state = reactive({ password: '', confirm: '' })
const form = useTemplateRef('form')

async function accept(e: FormSubmitEvent<{ password: string }>) {
  const { data, error } = await api.POST('/api/auth/accept-invite', { body: { token, password: e.data.password } })
  if (data) {
    user.value = data
    return navigateTo('/')
  }
  const code = errorBody(error)?.code
  if (code === 'invite_invalid' || code === 'invite_used' || code === 'invite_expired') problem.value = code
  // A malformed token is a 422 on the token field, which this form has no input for.
  else if (isTokenError(error)) problem.value = 'invite_invalid'
  else showError(error, form.value ?? undefined)
}

const isTokenError = (error: unknown) =>
  !!error && typeof error === 'object' && 'errors' in error && Array.isArray(error.errors) && error.errors.some(e => e?.field === 'token')
</script>

<template>
  <UCard class="w-full max-w-[420px]">
    <template #header>
      <h2 class="text-base font-medium text-highlighted">{{ t('invite.title') }}</h2>
    </template>
    <template v-if="problem">
      <UAlert color="error" variant="subtle" icon="i-lucide-circle-alert" :title="t(`errors.${problem}`)" :description="t(`invite.${problem}`)" role="alert" />
      <UButton to="/login" variant="outline" class="mt-5">{{ t('invite.toLogin') }}</UButton>
    </template>
    <template v-else>
      <p class="text-[13px] text-muted">{{ t('invite.notice') }}</p>
      <UForm ref="form" novalidate :schema="schema" :state="state" class="mt-5 flex flex-col gap-5" @submit="accept">
        <UFormField :label="t('auth.password')" name="password" :help="t('setup.passwordHint')">
          <UInput v-model="state.password" type="password" autocomplete="new-password" class="w-full" />
        </UFormField>
        <UFormField :label="t('setup.confirm')" name="confirm">
          <UInput v-model="state.confirm" type="password" autocomplete="new-password" class="w-full" />
        </UFormField>
        <div>
          <UButton type="submit" loading-auto class="h-11 px-6">{{ t('invite.submit') }}</UButton>
        </div>
      </UForm>
    </template>
  </UCard>
</template>
