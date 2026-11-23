import type { components } from '~/types/api'

// Two minutes keeps the recording far under the speech-to-text Model's 25 MiB default
// (opus or AAC at browser bitrates) and inside the server's 2-minute transcription timeout.
export const VOICE_MAX_SECONDS = 120

// Codes the UI explains itself; anything else is unexpected and shows the server's text and request id.
const known = ['voice_input_disabled', 'audio_too_large', 'payload_too_large', 'not_found', 'no_speech', 'unsupported_file_type', 'required', 'question_too_long', 'upstream_error']

// Voice input (ticket 11): record a question with MediaRecorder, send it to the App's speech-to-text
// Model, and hand the text to `onText`, which asks it like a typed question. Leaving (unmount) or
// cancelling stops the microphone and aborts the upload.
export function useVoice(appId: () => string | undefined, onText: (text: string) => void) {
  const { t } = useI18n()
  const api = useApi()
  const state = ref<'idle' | 'starting' | 'recording' | 'transcribing'>('idle')
  const seconds = ref(0)
  const error = ref<{ text: string, requestId?: string }>()

  let stream: MediaStream | undefined
  let recorder: MediaRecorder | undefined
  let timer: ReturnType<typeof setInterval> | undefined
  let controller: AbortController | undefined
  let send = false // whether the recorder's stop event transcribes or drops the recording
  let attempt = 0 // bumped by start() and cancel(): a getUserMedia that resolves for an older attempt is stale

  function release() {
    clearInterval(timer)
    stream?.getTracks().forEach(track => track.stop())
    stream = undefined
    recorder = undefined
  }

  async function start() {
    if (state.value !== 'idle') return
    error.value = undefined
    // No mediaDevices outside a secure context (plain http on a non-localhost address).
    if (!navigator.mediaDevices?.getUserMedia) return (error.value = { text: t('chat.voice.errors.insecure') })
    if (typeof MediaRecorder === 'undefined') return (error.value = { text: t('chat.voice.errors.unsupported') })
    state.value = 'starting'
    const mine = ++attempt
    let s: MediaStream
    try {
      s = await navigator.mediaDevices.getUserMedia({ audio: true })
    }
    catch (e) {
      if (mine !== attempt) return // cancelled meanwhile; a newer attempt owns the state
      state.value = 'idle'
      const name = e instanceof DOMException ? e.name : ''
      const key = name === 'NotAllowedError' || name === 'SecurityError' ? 'denied' : name === 'NotFoundError' ? 'noMic' : 'micFailed'
      error.value = { text: t(`chat.voice.errors.${key}`) }
      return
    }
    // Cancelled or unmounted while the browser asked: stop this stream, never the newer attempt's.
    if (mine !== attempt) return s.getTracks().forEach(track => track.stop())
    stream = s

    const chunks: Blob[] = []
    // Chrome and Firefox record opus in WebM, Safari AAC in MP4; otherwise the browser's default (Ogg, say).
    const mimeType = ['audio/webm;codecs=opus', 'audio/mp4'].find(m => MediaRecorder.isTypeSupported(m))
    try {
      const rec = new MediaRecorder(stream, mimeType ? { mimeType } : undefined)
      rec.ondataavailable = e => e.data.size && chunks.push(e.data)
      // Also fires when the browser ends the recording itself (microphone unplugged): send what there is.
      rec.onstop = () => {
        release()
        if (send && chunks.length) transcribe(new Blob(chunks, { type: rec.mimeType }))
        else state.value = 'idle'
      }
      rec.start()
      recorder = rec
    }
    catch {
      release()
      state.value = 'idle'
      error.value = { text: t('chat.voice.errors.unsupported') }
      return
    }
    send = true
    seconds.value = 0
    const started = Date.now()
    timer = setInterval(() => {
      seconds.value = Math.min(VOICE_MAX_SECONDS, Math.floor((Date.now() - started) / 1000))
      if (seconds.value >= VOICE_MAX_SECONDS) stop()
    }, 250)
    state.value = 'recording'
  }

  // Ends the recording and transcribes it.
  function stop() {
    if (recorder?.state !== 'recording') return
    send = true
    recorder.stop()
  }

  // Drops the recording, or aborts its transcription.
  function cancel() {
    send = false
    attempt++
    controller?.abort()
    controller = undefined
    if (recorder?.state === 'recording') return recorder.stop() // its stop event releases the mic
    release()
    state.value = 'idle' // when starting, start() releases the stream once it arrives
  }

  async function transcribe(blob: Blob) {
    const id = appId()
    if (!id) return (state.value = 'idle')
    state.value = 'transcribing'
    const mine = (controller = new AbortController())
    const body = new FormData()
    body.append('file', blob)
    try {
      // openapi-fetch sends FormData as is and lets the browser set the boundary; the generated type says string for binary.
      const { data, error: err } = await api.POST('/api/apps/{id}/transcripts', {
        params: { path: { id } },
        body: body as unknown as { file: string },
        signal: mine.signal,
      })
      if (data) onText(data.text)
      else error.value = describe(err)
    }
    catch (e) {
      if (!(e instanceof DOMException && e.name === 'AbortError')) error.value = { text: t('errors.network') }
    }
    finally {
      if (controller === mine) { // not cancelled: cancel() has already gone back to idle
        controller = undefined
        state.value = 'idle'
      }
    }
  }

  function describe(err: unknown) {
    const field = (err as Partial<components['schemas']['ValidationErrors']> | undefined)?.errors?.[0]
    const body = errorBody(err)
    const code = field?.code ?? body?.code
    // The Model's own reason (in English, from the provider) stays in the server log, found by the request id.
    if (code === 'upstream_error') return { text: t('chat.voice.errors.upstream_error'), requestId: body?.request_id }
    if (code && known.includes(code)) return { text: t(`chat.voice.errors.${code}`) }
    return { text: t('chat.voice.errors.failed', { reason: body?.message ?? field?.message ?? t('errors.unknown') }), requestId: body?.request_id }
  }

  onScopeDispose(cancel)
  return { state, seconds, error, start, stop, cancel }
}
