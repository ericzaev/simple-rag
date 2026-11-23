<script setup lang="ts">
// "API-ключи" tab (ApiKeys mockup, App scope): keys for the public Chat API on behalf of End Users.
const props = defineProps<{ app: App }>()

const { t } = useI18n()
const api = useApi()
const id = props.app.id
const path = { params: { path: { id } } }

const example = computed(() => `curl -N ${location.origin}/v1/apps/${id}/messages \\
  -H "Authorization: Bearer app_live_…" \\
  -H "Content-Type: application/json" \\
  -d '{"end_user":"crm-user-1842",
       "question":"${t('apiKeys.app.exampleQuestion')}",
       "filters":[{"field":"type","op":"eq","value":"supply"}]}'`)
const stream = `event: start        data: {"conversation_id":"…","message_id":"…"}
event: message      data: {"text":"…"}
event: message_end  data: {"answer":"…","citations":[…],"images":[{"image_id":"…","url":"/v1/images/…?exp=…&sig=…"}]}`
</script>

<template>
  <ApiKeysManager
    :list="() => api.GET('/api/apps/{id}/api-keys', path)"
    :create="body => api.POST('/api/apps/{id}/api-keys', { ...path, body })"
    :hint="t('apiKeys.app.hint', { id })"
  >
    <template #example>
      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('apiKeys.example') }}</h2>
        </template>
        <pre class="overflow-x-auto rounded-md bg-code-bg p-4 font-mono text-xs leading-relaxed text-code-text">{{ example }}

<span class="text-code-muted">{{ stream }}</span></pre>
        <p class="mt-3 text-xs text-muted">{{ t('apiKeys.app.exampleNote') }}</p>
      </UCard>
    </template>
    <template #aside>
      <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('apiKeys.app.otherScope')" role="status" />
    </template>
  </ApiKeysManager>
</template>
