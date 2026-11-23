<script setup lang="ts">
// A 409 in_use refusal: what blocks the change, each linked to where it can be fixed.
// `unknown`: shown when the server named nothing.
defineProps<{ title: string, usedBy: ModelUsage[], unknown: string }>()

const { t, te } = useI18n()
const kind = (k: string) => (te(`providers.usedKind.${k}`) ? t(`providers.usedKind.${k}`) : k)
// A Category's id is its App's: the Categories are edited there.
const link = (u: ModelUsage) => (u.kind === 'knowledge_base' ? `/knowledge-bases/${u.id}` : u.kind === 'app' || u.kind === 'category' ? `/apps/${u.id}` : undefined)
</script>

<template>
  <UAlert color="error" variant="subtle" icon="i-lucide-circle-alert" :title="title" role="alert">
    <template #description>
      <ul v-if="usedBy.length" class="list-disc ps-4">
        <li v-for="(u, i) in usedBy" :key="i">
          {{ kind(u.kind) }}
          <ULink v-if="link(u)" :to="link(u)" raw class="link">{{ t('common.quoted', { name: u.name }) }}</ULink>
          <template v-else>{{ t('common.quoted', { name: u.name }) }}</template>
        </li>
      </ul>
      <span v-else>{{ unknown }}</span>
    </template>
  </UAlert>
</template>
