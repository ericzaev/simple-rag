<script setup lang="ts">
import type { components } from '~/types/api'

// A running re-index's progress. Until the server counts the Chunks (or for an empty Knowledge Base) total is 0,
// so the bar just shows activity. Size and aria-label pass through to UProgress.
defineProps<{ reindex: components['schemas']['Reindex'] }>()
</script>

<template>
  <UProgress :model-value="reindex.total ? reindex.done : null" :max="reindex.total || 100" />
</template>
