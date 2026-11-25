<script setup lang="ts">
// The Preview (Main mockup): asks the saved App a question and streams the answer, with its trace.
// `voice`: the saved App has a speech-to-text Model, so the composer offers the microphone.
// `categorized`: the saved App has Categories (the trace shows the Category row).
// `kbIds`: the saved App's Knowledge Bases, whose Metadata Fields name the trace's filters.
const props = defineProps<{ appId: string, voice: boolean, categorized: boolean, kbIds: string[] }>()

const { t } = useI18n()
const api = useApi()
const fieldsOf = useMetadataFields(() => props.kbIds)
const fields = computed(() => fieldsOf())

// Follow-ups continue the Preview Conversation from the first `start` event, so Classification sees
// the history and the trace shows the rewritten Standalone Question. «Очистить» starts a new one.
let conversationId: string | undefined
async function send(question: string, signal: AbortSignal) {
  const post = () => api.POST('/api/apps/{id}/preview', {
    params: { path: { id: props.appId } },
    body: { question, conversation_id: conversationId },
    parseAs: 'stream',
    signal,
  })
  const res = await post()
  if (!conversationId || res.response.status !== 404) return res
  // The Conversation is gone: ask again in a new one.
  conversationId = undefined
  return post()
}
const { turns, streaming, ask, stop } = useChat(send, e => (conversationId = e.conversation_id))
const question = ref('')
const composer = useTemplateRef('composer')
function clear() {
  stop()
  turns.value = []
  conversationId = undefined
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
        <ChatAnswer :turn="turn" :anchor="`src-${i}`" admin :suggest="i === turns.length - 1 && !composer?.busy ? composer?.ask : undefined" />
        <ChatTrace v-if="turn.state === 'done'" :turn="turn" :open="i === turns.length - 1" :categorized :fields />
      </template>
    </div>

    <ChatComposer ref="composer" v-model="question" :streaming="streaming" :ask="ask" :voice-app="voice ? appId : undefined" class="mt-auto rounded-b-md" @stop="stop" />
  </section>
</template>
