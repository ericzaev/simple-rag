<script setup lang="ts">
// The question box under a chat: Enter sends, Shift+Enter breaks the line; Stop while an answer streams.
defineProps<{ streaming: boolean }>()
const emit = defineEmits<{ send: [question: string], stop: [] }>()
const question = defineModel<string>({ default: '' })

const { t } = useI18n()
const id = useId()

function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return
  e.preventDefault()
  emit('send', question.value)
}
</script>

<template>
  <form class="flex items-end gap-2 border-t border-default bg-card px-4 py-3 sm:px-6" @submit.prevent="emit('send', question)">
    <label :for="id" class="sr-only">{{ t('chat.composer.question') }}</label>
    <UTextarea
      :id="id"
      v-model="question"
      :rows="2"
      :maxlength="4000"
      :placeholder="t('chat.composer.placeholder')"
      :ui="{ base: 'rounded-md border border-line px-2.5 py-2 text-sm break-normal' }"
      class="min-w-0 flex-1"
      @keydown="onKeydown"
    />
    <UButton v-if="streaming" color="neutral" variant="outline" icon="i-lucide-square" class="h-11" @click="emit('stop')">{{ t('chat.composer.stop') }}</UButton>
    <UButton v-else type="submit" class="h-11" :disabled="!question.trim()">{{ t('chat.composer.send') }}</UButton>
  </form>
</template>
