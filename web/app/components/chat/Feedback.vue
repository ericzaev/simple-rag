<script setup lang="ts">
// 👍/👎 under an answer (Chat mockup). The rating shows at once and rolls back if the server refuses it;
// it can be changed but not cleared.
const props = defineProps<{ turn: ChatTurn }>()

const { t } = useI18n()
const api = useApi()
const showError = useApiErrors()

async function rate(rating: Feedback) {
  const turn = props.turn
  if (!turn.messageId || turn.feedback === rating) return
  const before = turn.feedback
  turn.feedback = rating
  try {
    const { error, response } = await api.PUT('/api/messages/{id}/feedback', { params: { path: { id: turn.messageId } }, body: { rating } })
    if (response.ok) return
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  turn.feedback = before
}

const buttons = computed(() => [
  { rating: 'up' as const, icon: 'i-lucide-thumbs-up', label: t('chat.feedback.up') },
  { rating: 'down' as const, icon: 'i-lucide-thumbs-down', label: t('chat.feedback.down') },
])
</script>

<template>
  <div role="group" :aria-label="t('chat.feedback.label')" class="flex gap-2">
    <UButton
      v-for="b in buttons"
      :key="b.rating"
      :icon="b.icon"
      :color="turn.feedback === b.rating ? 'primary' : 'neutral'"
      :variant="turn.feedback === b.rating ? 'solid' : 'outline'"
      :aria-label="b.label"
      :aria-pressed="turn.feedback === b.rating"
      class="size-11 px-0 sm:size-9"
      @click="rate(b.rating)"
    />
  </div>
</template>
