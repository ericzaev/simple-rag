<script setup lang="ts">
// Chunk text with its Image markers never shown raw: as small images where there is room
// (`images`, the Document's Chunks), otherwise as a compact icon (two-line source and trace previews).
const props = defineProps<{ text: string, images?: boolean }>()

const { t } = useI18n()
const parts = computed(() => splitImages(props.text))
</script>

<template>
  <template v-for="(p, i) in parts" :key="i">
    <template v-if="p.text">{{ p.text }}</template>
    <ContentImage v-else-if="images" :id="p.image!" :alt="t('images.alt')" class="h-14 min-w-14 p-1 align-middle" />
    <span v-else role="img" :aria-label="t('images.alt')"><UIcon name="i-lucide-image" class="size-3.5 align-[-2px] text-toned" /></span>
  </template>
</template>
