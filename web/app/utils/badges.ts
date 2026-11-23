import type { BadgeProps } from '@nuxt/ui'
import type { User } from '~/composables/useApi'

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
