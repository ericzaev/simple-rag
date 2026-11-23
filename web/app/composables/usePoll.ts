// nuxt skill, Polling: run `tick` every 2 s while `active()` holds; stops when it doesn't and on unmount.
// A tick waits for the previous one, so a slow server never gets overlapping requests.
export function usePoll(active: () => boolean, tick: () => Promise<unknown>) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let run = 0 // bumped on every start and stop, so a tick in flight from an older run doesn't reschedule
  const schedule = (r: number) => {
    timer = setTimeout(async () => {
      await tick().catch(() => {}) // network failure: the client's onError already showed a toast
      if (r === run) schedule(r)
    }, 2000)
  }
  watch(active, (on) => {
    run++
    clearTimeout(timer)
    if (on) schedule(run)
  }, { immediate: true })
  onScopeDispose(() => {
    run++
    clearTimeout(timer)
  })
}
