<script setup lang="ts">
// "API-ключи" tab (ApiKeys mockup, Knowledge Base scope): keys for the public Documents API.
const props = defineProps<{ knowledgeBase: KnowledgeBase }>()

const { t } = useI18n()
const api = useApi()
const id = props.knowledgeBase.id
const path = { params: { path: { id } } }

const example = computed(() => `curl -X PUT ${location.origin}/v1/knowledge-bases/${id}/documents-by-external-id/contract-15 \\
  -H "Authorization: Bearer kb_live_…" \\
  -H "Content-Type: application/json" \\
  -d '{"title":"${t('apiKeys.kb.exampleTitle')}",
       "text":"…",
       "metadata":{}}'`)
</script>

<template>
  <ApiKeysManager
    :list="() => api.GET('/api/knowledge-bases/{id}/api-keys', path)"
    :create="body => api.POST('/api/knowledge-bases/{id}/api-keys', { ...path, body })"
    :hint="t('apiKeys.kb.hint', { id })"
  >
    <template #example>
      <UCard variant="outline">
        <template #header>
          <h2 class="text-base font-medium text-highlighted">{{ t('apiKeys.example') }}</h2>
        </template>
        <pre class="overflow-x-auto rounded-md bg-code-bg p-4 font-mono text-xs leading-relaxed text-code-text">{{ example }}</pre>
        <p class="mt-3 text-xs text-muted">{{ t('apiKeys.kb.exampleNote') }}</p>
      </UCard>
    </template>
    <template #aside>
      <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('apiKeys.kb.otherScope')" role="status" />
    </template>
  </ApiKeysManager>
</template>
