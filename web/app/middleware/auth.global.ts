// Every page except /login and /invite needs a session. Only a 401 means "log in"; a 500 or a network
// failure keeps the User on the page with a toast, and the next navigation checks again.
// Admin pages (layout: 'admin') are for Admins only: a Member is sent to chat.
export default defineNuxtRouteMiddleware(async (to) => {
  if (to.path === '/login' || to.path === '/invite') return
  const user = useUser()
  if (!user.value) {
    let res
    try {
      res = await useApi().GET('/api/auth/me')
    }
    catch {
      return // the client's onError already showed the network toast
    }
    if (!res.data) {
      if (res.response.status === 401) return navigateTo('/login')
      return useApiErrors()(res.error)
    }
    user.value = res.data
  }
  if (to.meta.layout === 'admin' && user.value.role !== 'admin') {
    const nuxtApp = useNuxtApp()
    nuxtApp.vueApp.runWithContext(useToast).add({ color: 'warning', title: nuxtApp.$i18n.t('errors.forbidden') })
    return navigateTo('/chat')
  }
})
