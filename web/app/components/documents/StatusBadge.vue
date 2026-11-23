<script setup lang="ts">
// Document Status as its badge (uiux skill, Status colors); work in progress spins.
defineProps<{ status: KbDocument['status'] }>()
const { t } = useI18n()
</script>

<template>
  <UBadge
    v-bind="documentStatusBadge[status]"
    :icon="status === 'indexing' || status === 'transcribing' ? 'i-lucide-loader-circle' : undefined"
    :ui="{ leadingIcon: 'size-3 animate-spin motion-reduce:animate-none' }"
  >
    {{ t(`documents.status.${status}`) }}
  </UBadge>
</template>
