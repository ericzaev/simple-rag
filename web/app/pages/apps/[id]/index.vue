<script setup lang="ts">
// Settings tab: the App's settings on the left, Preview on the right (Main mockup).
defineProps<{ app: App }>()
defineEmits<{ saved: [app: App] }>()
</script>

<template>
  <div class="mt-6 flex flex-wrap items-start gap-6">
    <AppsForm :app="app" class="flex-[1_1_520px]" @saved="(a: App) => $emit('saved', a)" />
    <AppsPreview :app-id="app.id" :voice="!!app.speech_to_text_model_id" :categorized="app.categories.length > 0" :kb-ids="app.knowledge_base_ids" class="flex-[1_1_440px]" />
  </div>
</template>
