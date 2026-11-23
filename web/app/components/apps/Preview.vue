<script setup lang="ts">
// The Preview (Main mockup): asks the saved App a question and streams the answer, with its trace.
const props = defineProps<{ appId: string }>()

const { t } = useI18n()
const api = useApi()

const { turns, streaming, ask, stop } = useChat((question, signal) => api.POST('/api/apps/{id}/preview', {
  params: { path: { id: props.appId } },
  body: { question },
  parseAs: 'stream',
  signal,
}))
const question = ref('')
function send(q: string) {
  if (ask(q)) question.value = ''
}
function clear() {
  stop()
  turns.value = []
}
</script>

<template>
  <section :aria-label="t('apps.preview.title')" class="flex min-w-0 flex-col rounded-md border border-default bg-card shadow-card">
    <div class="flex items-center gap-3 border-b border-default py-2 ps-5 pe-3">
      <h2 class="text-base font-medium text-highlighted">{{ t('apps.preview.title') }}</h2>
      <UBadge color="neutral" variant="subtle">{{ t('apps.preview.notLogged') }}</UBadge>
      <UButton variant="link" class="ms-auto" :disabled="!turns.length" @click="clear">{{ t('apps.preview.clear') }}</UButton>
    </div>

    <div class="flex flex-col gap-4 p-5" aria-live="polite">
      <p v-if="!turns.length" class="py-6 text-center text-[13px] text-muted">{{ t('apps.preview.empty') }}</p>

      <template v-for="(turn, i) in turns" :key="i">
        <ChatAnswer :turn="turn" :anchor="`src-${i}`" admin />
        <ChatTrace v-if="turn.state === 'done'" :turn="turn" :open="i === turns.length - 1" />
      </template>
    </div>

    <ChatComposer v-model="question" :streaming="streaming" class="mt-auto rounded-b-md" @send="send" @stop="stop" />
  </section>
</template>
