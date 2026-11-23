import createClient from 'openapi-fetch'
import type { paths } from '~/types/api'

// One typed client for the whole app: same origin, session cookie, and any 401 sends the User to /login.
export default defineNuxtPlugin((nuxtApp) => {
  const api = createClient<paths>({ baseUrl: '', credentials: 'include' })
  api.use({
    async onResponse({ request, response }) {
      // login answers 401 for wrong credentials, and /me is checked by the auth middleware itself.
      if (response.status !== 401 || /\/api\/auth\/(login|me)$/.test(new URL(request.url).pathname)) return
      useUser().value = null
      await nuxtApp.runWithContext(() => navigateTo('/login'))
    },
    onError() {
      nuxtApp.runWithContext(() => nuxtApp.vueApp.runWithContext(() => useToast().add({ color: 'error', title: nuxtApp.$i18n.t('errors.network') })))
    },
  })
  return { provide: { api } }
})
