export default defineAppConfig({
  ui: {
    colors: { primary: 'clarity', info: 'clarity', neutral: 'neutral' },
    button: {
      slots: { base: 'h-9 px-4 text-xs font-semibold uppercase tracking-[0.12em] rounded-md justify-center' },
      // `variant="suggestion"`: a Suggested Question under an answer. Its own variant, so no other button
      // changes; styled below, as compound classes come after the size ones (text-sm, py-1.5) and win.
      variants: { variant: { suggestion: '' } },
      compoundVariants: [
        { color: 'primary', variant: 'solid', class: 'hover:bg-clarity-700' },
        // Action inside a warning alert: yellow-500 on the warning background fails contrast.
        { color: 'warning', variant: 'link', class: 'text-warn-text hover:text-warn-text hover:underline' },
        // A quiet text action beside content (clear a value, clear filters): reads as a link, not a Clarity button.
        { color: 'neutral', variant: 'link', class: 'h-auto normal-case tracking-normal font-medium' },
        // A Suggested Question (`variant="suggestion"`): primary outline, its text as typed (not uppercase) and wrapping.
        {
          variant: 'suggestion',
          class: 'h-auto min-h-11 sm:min-h-9 py-2 justify-start text-start text-[13px] font-normal normal-case tracking-normal whitespace-normal break-words text-primary ring ring-inset ring-primary/50 hover:bg-primary/10 active:bg-primary/10 outline-primary/25 focus-visible:outline-3 focus-visible:ring-primary',
        },
      ],
    },
    input: {
      slots: {
        base: 'h-7 px-0 rounded-none bg-transparent border-b border-line read-only:border-dashed focus:border-primary aria-invalid:border-b-2 aria-invalid:border-invalid',
      },
      variants: { size: { md: { base: 'px-0 py-1 text-[13px] md:text-[13px]' } } },
      // Clarity marks an invalid field with its underline only (aria-invalid above), not a ring.
      compoundVariants: [{ highlight: true, class: 'ring-0' }],
      defaultVariants: { variant: 'none' },
    },
    // Same underline as input (Knowledge Base pickers).
    select: {
      slots: {
        base: 'h-7 rounded-none bg-transparent border-b border-line focus-visible:border-primary aria-invalid:border-b-2 aria-invalid:border-invalid',
      },
      variants: { size: { md: { base: 'ps-0 py-1 text-[13px]', trailing: 'pe-0' } } },
      compoundVariants: [{ highlight: true, class: 'ring-0' }],
      defaultVariants: { variant: 'none' },
    },
    // Same underline as input (number Metadata values).
    inputNumber: {
      slots: {
        base: 'h-7 px-0 rounded-none bg-transparent border-b border-line read-only:border-dashed focus:border-primary aria-invalid:border-b-2 aria-invalid:border-invalid',
      },
      variants: { size: { md: 'px-0 py-1 text-[13px] md:text-[13px]' } },
      compoundVariants: [{ highlight: true, class: 'ring-0' }],
      defaultVariants: { variant: 'none' },
    },
    // Same underline as select; grows with the chosen chips (App Knowledge Bases).
    selectMenu: {
      slots: {
        base: 'min-h-7 rounded-none bg-transparent border-b border-line focus-visible:border-primary aria-invalid:border-b-2 aria-invalid:border-invalid',
      },
      variants: { size: { md: { base: 'ps-0 py-1 text-[13px]', trailing: 'pe-0' } } },
      compoundVariants: [{ highlight: true, class: 'ring-0' }],
      defaultVariants: { variant: 'none' },
    },
    // Same underline as input; used read-only for values too long for one line (invite links).
    textarea: {
      slots: { base: 'rounded-none bg-transparent border-b border-line read-only:border-dashed focus:border-primary resize-none break-all' },
      variants: { size: { md: { base: 'px-0 py-1 text-[13px]' } } },
      compoundVariants: [{ highlight: true, class: 'ring-0' }],
      defaultVariants: { variant: 'none' },
    },
    alert: {
      compoundVariants: [
        { color: 'success', variant: 'subtle', class: { root: 'bg-ok-bg text-ok-text ring-ok-line' } },
        { color: 'info', variant: 'subtle', class: { root: 'bg-clarity-50 text-clarity-900 ring-clarity-400' } },
        { color: 'warning', variant: 'subtle', class: { root: 'bg-warn-bg text-warn-text ring-warn-line' } },
        { color: 'error', variant: 'subtle', class: { root: 'bg-bad-bg text-bad-text ring-bad-line' } },
      ],
    },
    // One badge kind per status (uiux skill, Status colors); "off" is neutral outline. See utils/badges.ts.
    badge: {
      variants: { size: { md: { base: 'h-[22px] px-2.5 gap-1.5 text-[11px] whitespace-nowrap rounded-full' } } },
      compoundVariants: [
        { color: 'success', variant: 'subtle', class: 'bg-ok-bg text-ok-text ring-ok-line' },
        { color: 'info', variant: 'subtle', class: 'bg-clarity-50 text-clarity-700 ring-clarity-400' },
        { color: 'warning', variant: 'subtle', class: 'bg-warn-bg text-warn-text ring-warn-line' },
        { color: 'error', variant: 'subtle', class: 'bg-bad-bg text-bad-text ring-bad-line' },
        { color: 'neutral', variant: 'subtle', class: 'bg-quiet-bg text-toned ring-line' },
        { color: 'neutral', variant: 'outline', class: 'bg-card text-muted ring-line' },
        // Only for the embedding Model type label.
        { color: 'secondary', variant: 'subtle', class: 'bg-purple-bg text-purple-text ring-purple-line' },
      ],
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
