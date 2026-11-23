// uiux skill, Lists: "сегодня, 10:05" or "вчера, 18:40" for the last two days, "12.03.2024" otherwise.
export function useWhen() {
  const { t, locale } = useI18n()
  return (iso: string) => {
    const d = new Date(iso)
    const days = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 86_400_000)
    const time = d.toLocaleTimeString(locale.value, { hour: '2-digit', minute: '2-digit' })
    if (days === 0) return t('common.today', { time })
    if (days === 1) return t('common.yesterday', { time })
    return d.toLocaleDateString(locale.value, { day: '2-digit', month: '2-digit', year: 'numeric' })
  }
}
