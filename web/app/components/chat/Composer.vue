<script setup lang="ts">
// The question box under a chat: Enter sends, Shift+Enter breaks the line; Stop while an answer streams.
// `ask` starts the answer and says whether it could. With `voiceApp` (the App's id, when it has voice
// input) a microphone records the question, which is transcribed and asked at once, like a typed one.
const props = defineProps<{ streaming: boolean, ask: (question: string) => boolean, voiceApp?: string }>()
const emit = defineEmits<{ stop: [] }>()
const question = defineModel<string>({ default: '' })

const { t } = useI18n()
const route = useRoute()
const id = useId()

function send() {
  if (busy.value || !props.ask(question.value)) return
  question.value = ''
  voice.error.value = undefined
}
function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return
  e.preventDefault()
  send()
}

// The transcript is asked as is; a typed draft stays in the box. Should the transcript ever be refused,
// it goes into the box (after the draft, if any) instead of being lost.
const voice = useVoice(() => props.voiceApp, (text) => {
  if (!props.ask(text)) question.value = question.value.trim() ? `${question.value}\n${text}` : text
})
const recording = computed(() => voice.state.value === 'recording')
const transcribing = computed(() => voice.state.value === 'transcribing')
// From the permission prompt to the transcript, nothing typed is sent: an answer must not start streaming
// under a recording. The mic itself stays the way to stop a running recording.
const busy = computed(() => voice.state.value !== 'idle')
// Another App or Conversation was opened: a recording made for the old one is dropped.
watch([() => props.voiceApp, () => route.path], () => voice.cancel())

// When recording or transcribing ends, the focus is on a control that was disabled or is gone (Send, the
// mic, Cancel) or has fallen to the page: put it where the User goes next. The box after an error or a sent
// question (the mic is disabled while the answer streams), the mic after a cancel.
const micId = useId()
const form = useTemplateRef('form')
watch(voice.state, (now, was) => {
  if (now !== 'idle' || (was !== 'recording' && was !== 'transcribing')) return
  nextTick(() => {
    const active = document.activeElement
    if (active && active !== document.body && !form.value?.contains(active)) return // the User moved on
    document.getElementById(voice.error.value || props.streaming ? id : micId)?.focus()
  })
})

// A Suggested Question is sent like a typed one. Its button goes away with it, so the focus goes to the box.
// The parent hides the buttons while `busy`: nothing is sent under a recording.
defineExpose({
  busy,
  ask(text: string) {
    if (busy.value || !props.ask(text)) return
    voice.error.value = undefined
    document.getElementById(id)?.focus()
  },
})

const clock = (s: number) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
const status = computed(() => (recording.value ? t('chat.voice.recordingStarted') : transcribing.value ? t('chat.voice.transcribing') : ''))
</script>

<template>
  <form ref="form" class="flex flex-col gap-2 border-t border-default bg-card px-4 py-3 sm:px-6" @submit.prevent="send">
    <UAlert
      v-if="voice.error.value"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :description="[voice.error.value.text, voice.error.value.requestId && t('errors.requestId', { id: voice.error.value.requestId })].filter(Boolean).join(' ')"
      :ui="{ root: 'p-2.5', description: 'text-xs' }"
      role="alert"
    />
    <span class="sr-only" aria-live="polite">{{ status }}</span>

    <div class="flex items-end gap-2">
      <div v-if="recording || transcribing" class="flex min-h-[63px] min-w-0 flex-1 flex-wrap items-center gap-x-3 rounded-md border border-line px-3 py-2 text-sm">
        <template v-if="recording">
          <span class="size-2.5 flex-none animate-pulse rounded-full bg-error motion-reduce:animate-none" aria-hidden="true" />
          <span>{{ t('chat.voice.recording') }}</span>
          <span role="timer" class="text-muted tabular-nums">{{ clock(voice.seconds.value) }} / {{ clock(VOICE_MAX_SECONDS) }}</span>
        </template>
        <template v-else>
          <UIcon name="i-lucide-loader-circle" class="size-4 flex-none animate-spin text-muted motion-reduce:animate-none" />
          <span>{{ t('chat.voice.transcribing') }}</span>
        </template>
        <UButton variant="link" class="ms-auto h-11 px-1" @click="voice.cancel">{{ t('common.cancel') }}</UButton>
      </div>
      <template v-else>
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
      </template>

      <UButton
        v-if="voiceApp"
        :id="micId"
        icon="i-lucide-mic"
        :variant="recording ? 'solid' : 'outline'"
        :aria-label="t('chat.voice.button')"
        :aria-pressed="recording"
        :title="t(recording ? 'chat.voice.stopHint' : 'chat.voice.button')"
        :disabled="!recording && (streaming || busy)"
        class="size-11 flex-none justify-center px-0"
        @click="recording ? voice.stop() : voice.start()"
      />
      <UButton v-if="streaming" color="neutral" variant="outline" icon="i-lucide-square" class="h-11" @click="emit('stop')">{{ t('chat.composer.stop') }}</UButton>
      <UButton v-else type="submit" class="h-11" :loading="transcribing" :disabled="busy || !question.trim()">{{ t('chat.composer.send') }}</UButton>
    </div>
  </form>
</template>
