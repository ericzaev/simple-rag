<script setup lang="ts">
// One Image (ADR 0007), served after the session check. The parent's class sizes the box: the box
// has a fixed height so nothing jumps when the image loads, and the image is never scaled up.
// It links to the full size. A 404 (gone, not visible to this User, or its Document re-indexing)
// leaves a placeholder, retried once after a few seconds and again when `id` changes.
const props = defineProps<{ id: string, alt: string }>()

const { t } = useI18n()
const broken = ref(false)
let retried = false
let timer: ReturnType<typeof setTimeout> | undefined
function onError() {
  broken.value = true
  if (retried) return
  retried = true
  timer = setTimeout(() => (broken.value = false), 5000)
}
watch(() => props.id, () => {
  clearTimeout(timer)
  broken.value = retried = false
})
onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <span v-if="broken" role="img" :aria-label="t('images.unavailable')" :title="t('images.unavailable')" class="inline-flex items-center justify-center rounded-sm border border-dashed border-default text-muted">
    <UIcon name="i-lucide-image-off" class="size-5" />
  </span>
  <a v-else :href="`/api/images/${id}`" target="_blank" class="inline-flex items-center justify-center rounded-sm border border-default bg-card">
    <img :src="`/api/images/${id}`" :alt loading="lazy" decoding="async" class="max-h-full max-w-full object-contain" @error="onError">
  </a>
</template>
