import type { RadioGroupItem } from '@nuxt/ui'

// Role choices with what each role can do, as in the Users mockup.
export function useRoleItems() {
  const { t } = useI18n()
  return computed<RadioGroupItem[]>(() => (['member', 'admin'] as const).map(value => ({
    value,
    label: t(`users.role.${value}`),
    description: t(`users.roleHint.${value}`),
  })))
}
