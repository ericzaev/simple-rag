const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte'] as const

// File size in the UI language, binary steps: 1,3 МБ / 1.3 MB.
export function formatSize(bytes: number, locale: string) {
  let i = 0
  while (bytes >= 1024 && i < units.length - 1) {
    bytes /= 1024
    i++
  }
  return new Intl.NumberFormat(locale, { style: 'unit', unit: units[i], maximumFractionDigits: i ? 1 : 0 }).format(bytes)
}
