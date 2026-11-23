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

// uiux skill, Status colors: ready success, indexing info, needs metadata warning, failed danger, queued neutral, disabled off.
export const documentStatusBadge: Record<KbDocument['status'], Kind> = {
  queued: { color: 'neutral', variant: 'subtle' },
  indexing: { color: 'info', variant: 'subtle' },
  ready: { color: 'success', variant: 'subtle' },
  failed: { color: 'error', variant: 'subtle' },
  needs_metadata: { color: 'warning', variant: 'subtle' },
  disabled: { color: 'neutral', variant: 'outline' },
}
