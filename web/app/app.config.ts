export default defineAppConfig({
  ui: {
    colors: { primary: 'clarity', info: 'clarity', neutral: 'neutral' },
    button: {
      slots: { base: 'h-9 px-4 text-xs font-semibold uppercase tracking-[0.12em] rounded-md justify-center' },
      compoundVariants: [{ color: 'primary', variant: 'solid', class: 'hover:bg-clarity-700' }],
    },
    input: {
      slots: {
        base: 'h-7 px-0 rounded-none bg-transparent border-b border-line focus:border-primary aria-invalid:border-b-2 aria-invalid:border-invalid',
      },
      variants: { size: { md: { base: 'px-0 py-1 text-[13px] md:text-[13px]' } } },
      // Clarity marks an invalid field with its underline only (aria-invalid above), not a ring.
      compoundVariants: [{ highlight: true, class: 'ring-0' }],
      defaultVariants: { variant: 'none' },
    },
    alert: {
      compoundVariants: [{ color: 'info', variant: 'subtle', class: { root: 'bg-clarity-50 text-clarity-900 ring-clarity-400' } }],
    },
    formField: {
      slots: { label: 'text-xs font-semibold text-toned', help: 'mt-0.5 text-[11px]', error: 'mt-0.5 text-xs' },
    },
    card: {
      slots: {
        root: 'rounded-md shadow-card',
        header: 'min-h-13 flex items-center px-5 py-1 sm:px-5',
        body: 'p-5 sm:p-5',
      },
      variants: { variant: { outline: { root: 'bg-card' } } },
    },
    empty: {
      variants: { variant: { outline: { root: 'rounded-md bg-card shadow-card' } } },
    },
  },
})
