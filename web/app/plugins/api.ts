import createClient from 'openapi-fetch'
import type { paths } from '~/types/api'

// One typed client for the whole app: same origin, session cookie, and any 401 sends the User to /login.
export default defineNuxtPlugin((nuxtApp) => {
  const api = createClient<paths>({ baseUrl: '', credentials: 'include' })
  api.use({
    async onResponse({ request, response }) {
      const path = new URL(request.url).pathname
      // 403: the role may have changed since /me was cached (an Admin demoted elsewhere). Re-read it,
      // and a User who is no longer an Admin leaves the admin UI. This is the one place a 403 is shown.
      if (response.status === 403 && path !== '/api/auth/me') { // never re-read /me on its own 403: that would loop
        const user = await nuxtApp.runWithContext(useUser)
        nuxtApp.runWithContext(() => nuxtApp.vueApp.runWithContext(() => useToast().add({ color: 'warning', title: nuxtApp.$i18n.t('errors.forbidden') })))
        const me = await api.GET('/api/auth/me').catch(() => undefined)
        if (!me?.data) return
        user.value = me.data
        if (me.data.role !== 'admin') await nuxtApp.runWithContext(() => navigateTo('/chat'))
        return
      }
      // login answers 401 for wrong credentials, and /me is checked by the auth middleware itself.
      if (response.status !== 401 || /\/api\/auth\/(login|me)$/.test(path)) return
      useUser().value = null
      await nuxtApp.runWithContext(() => navigateTo('/login'))
    },
    onError({ error }) {
      if (error instanceof DOMException && error.name === 'AbortError') return // the caller aborted on purpose (Preview Stop)
      nuxtApp.runWithContext(() => nuxtApp.vueApp.runWithContext(() => useToast().add({ color: 'error', title: nuxtApp.$i18n.t('errors.network') })))
    },
  })
  return { provide: { api } }
})
