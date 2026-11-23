import type { BadgeProps } from '@nuxt/ui'
import type { KbDocument, Model, User } from '~/composables/useApi'

type Kind = Pick<BadgeProps, 'color' | 'variant'>

// uiux skill, Status colors: Admin role is info, Member neutral; active success, invited warning, deactivated off.
export const roleBadge: Record<User['role'], Kind> = {
  admin: { color: 'info', variant: 'subtle' },
  member: { color: 'neutral', variant: 'subtle' },
}

export const statusBadge: Record<User['status'], Kind> = {
  active: { color: 'success', variant: 'subtle' },
  invited: { color: 'warning', variant: 'subtle' },
  deactivated: { color: 'neutral', variant: 'outline' },
}

// Providers mockup: chat info, embedding purple, speech-to-text neutral.
export const modelTypeBadge: Record<Model['type'], Kind> = {
  'chat': { color: 'info', variant: 'subtle' },
  'embedding': { color: 'secondary', variant: 'subtle' },
  'speech-to-text': { color: 'neutral', variant: 'subtle' },
}

// One uploaded file's outcome. Accepted means queued, not done, so it wears the queued badge.
export type UploadOutcome = 'waiting' | 'uploading' | 'accepted' | 'duplicate' | 'too_large' | 'audio_too_large' | 'unsupported' | 'no_speech_model' | 'error'
export const uploadOutcomeBadge: Record<UploadOutcome, Kind> = {
  waiting: { color: 'neutral', variant: 'outline' },
  uploading: { color: 'info', variant: 'subtle' },
  accepted: { color: 'neutral', variant: 'subtle' },
  duplicate: { color: 'warning', variant: 'subtle' },
  too_large: { color: 'error', variant: 'subtle' },
  audio_too_large: { color: 'error', variant: 'subtle' },
  no_speech_model: { color: 'error', variant: 'subtle' },
  unsupported: { color: 'error', variant: 'subtle' },
  error: { color: 'error', variant: 'subtle' },
}

// uiux skill, Status colors: ready success, transcribing and indexing info, needs metadata warning, failed danger, queued neutral, disabled off.
export const documentStatusBadge: Record<KbDocument['status'], Kind> = {
  queued: { color: 'neutral', variant: 'subtle' },
  transcribing: { color: 'info', variant: 'subtle' },
  indexing: { color: 'info', variant: 'subtle' },
  ready: { color: 'success', variant: 'subtle' },
  failed: { color: 'error', variant: 'subtle' },
  needs_metadata: { color: 'warning', variant: 'subtle' },
  disabled: { color: 'neutral', variant: 'outline' },
}

// Still on its way to ready or failed: lists and pages poll while this holds.
export const inProgress = (s: KbDocument['status']) => s === 'queued' || s === 'transcribing' || s === 'indexing'
