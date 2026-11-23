// Every page except /login needs a session. Only a 401 means "log in"; a 500 or a network
// failure keeps the User on the page with a toast, and the next navigation checks again.
export default defineNuxtRouteMiddleware(async (to) => {
  if (to.path === '/login') return
  const user = useUser()
  if (user.value) return
  let res
  try {
    res = await useApi().GET('/api/auth/me')
  }
  catch {
    return // the client's onError already showed the network toast
  }
  if (res.data) {
    user.value = res.data
    return
  }
  if (res.response.status === 401) return navigateTo('/login')
  useApiErrors()(res.error)
})
