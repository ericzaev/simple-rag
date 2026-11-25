<script setup lang="ts">
// Member chat (Chat mockup): Apps and the User's own Conversations with the chosen App on the left,
// the open Conversation on the right. /chat, /chat/:appId (a new Conversation), /chat/:appId/:conversationId.
// One page for all three, kept mounted (key), so starting a Conversation can put its id in the URL mid-stream.
definePageMeta({ layout: 'chat', key: 'chat' })

const { t } = useI18n()
const api = useApi()
const route = useRoute()
const router = useRouter()
const user = useUser()
const showError = useApiErrors()
const when = useWhen()
useHead({ title: () => t('nav.chat') })

const appId = computed(() => (route.params.appId as string) || undefined)
const routeConversationId = computed(() => (route.params.conversationId as string) || undefined)

const apps = ref<ChatApp[]>([])
const appsFailed = ref(false)
async function loadApps() {
  appsFailed.value = false
  try {
    const { data, error } = await api.GET('/api/chat/apps')
    if (data) {
      apps.value = data.items
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  appsFailed.value = true
}
await loadApps()
const app = computed(() => apps.value.find(a => a.id === appId.value))

// The User's own Conversations with the App, newest first, one cursor page at a time.
const conversations = ref<ConversationSummary[]>([])
const nextCursor = ref<string>()
const conversationsFailed = ref(false)
async function loadConversations(cursor?: string) {
  const id = app.value?.id
  if (!id) return
  conversationsFailed.value = false
  try {
    const { data, error } = await api.GET('/api/apps/{id}/conversations', { params: { path: { id }, query: { cursor } } })
    if (id !== appId.value) return // another App was chosen meanwhile
    if (data) {
      conversations.value = cursor ? [...conversations.value, ...data.items] : data.items
      nextCursor.value = data.next_cursor
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  if (!cursor) conversationsFailed.value = true
}

// The open Conversation; undefined until the first answer of a new one starts.
const conversationId = ref<string>()
const failure = ref<'not_found' | 'failed'>()
const { turns, streaming, ask, stop } = useChat(
  (question, signal) => api.POST('/api/apps/{id}/messages', {
    params: { path: { id: appId.value! } },
    body: { question, conversation_id: conversationId.value },
    parseAs: 'stream',
    signal,
  }),
  (start) => {
    if (conversationId.value) return
    conversationId.value = start.conversation_id
    router.replace(`/chat/${appId.value}/${start.conversation_id}`)
  },
)
// Every finished turn changes the list: a new Conversation appears, a resumed one moves to the top.
watch(streaming, (on) => {
  if (!on) loadConversations()
})
const question = ref('')
const composer = useTemplateRef('composer')

async function openConversation(id: string) {
  try {
    const { data, error, response } = await api.GET('/api/conversations/{id}', { params: { path: { id } } })
    if (conversationId.value !== id) return // another Conversation was opened meanwhile
    // Another User's, a Preview, or one of another App: none can be continued here.
    if (response.status === 404 || (data && (data.preview || data.app_id !== appId.value))) {
      failure.value = 'not_found'
      return
    }
    if (data) {
      turns.value = messagesToTurns(data.messages)
      return
    }
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  failure.value = 'failed'
}

function retry() {
  failure.value = undefined
  if (conversationId.value) openConversation(conversationId.value)
}

watch([appId, routeConversationId], ([a, c], old) => {
  if (c && c === conversationId.value) return // the id a new Conversation just put in the URL
  stop()
  turns.value = []
  failure.value = undefined
  conversationId.value = c
  if (a !== old?.[0]) {
    conversations.value = []
    nextCursor.value = undefined
    loadConversations()
  }
  if (c && app.value) openConversation(c)
}, { immediate: true })

const title = computed(() => conversations.value.find(c => c.id === conversationId.value)?.first_question
  ?? turns.value[0]?.question
  ?? t('chat.newConversation'))
const isAdmin = computed(() => user.value?.role === 'admin')

const navLink = 'flex items-center gap-2.5 px-5 py-2 text-default hover:bg-nav-active/60'
</script>

<template>
  <div class="flex flex-1 flex-wrap">
    <nav :aria-label="t('chat.nav')" class="flex max-w-full flex-[1_1_240px] flex-col gap-1 border-default bg-nav py-5 sm:max-w-[280px] sm:border-e">
      <h2 class="px-5 pb-1.5 text-[11px] font-semibold uppercase tracking-[0.08em] text-toned">{{ t('chat.apps') }}</h2>
      <NuxtLink
        v-for="a in apps"
        :key="a.id"
        :to="`/chat/${a.id}`"
        :aria-current="a.id === appId ? 'page' : undefined"
        :class="[navLink, a.id === appId && 'bg-nav-active font-medium text-highlighted']"
      >
        <UIcon name="i-lucide-message-square" class="size-4 flex-none" />
        <span class="min-w-0 flex-1 truncate">{{ a.name }}</span>
        <UBadge v-if="!a.published" color="neutral" variant="subtle">{{ t('chat.draft') }}</UBadge>
      </NuxtLink>

      <template v-if="app">
        <div class="flex items-center justify-between px-5 pt-5 pb-1.5">
          <h2 class="text-[11px] font-semibold uppercase tracking-[0.08em] text-toned">{{ t('chat.conversations') }}</h2>
          <UButton
            :to="`/chat/${app.id}`"
            icon="i-lucide-plus"
            variant="outline"
            :aria-label="t('chat.newConversation')"
            class="size-11 bg-card px-0 sm:size-9"
          />
        </div>
        <p v-if="conversationsFailed" class="px-5 text-xs text-failure">
          {{ t('chat.conversationsFailed') }}
          <UButton variant="link" class="h-auto px-0" @click="loadConversations()">{{ t('common.retry') }}</UButton>
        </p>
        <p v-else-if="!conversations.length" class="px-5 text-xs text-muted">{{ t('chat.noConversations') }}</p>
        <NuxtLink
          v-for="c in conversations"
          :key="c.id"
          :to="`/chat/${app.id}/${c.id}`"
          :aria-current="c.id === conversationId ? 'page' : undefined"
          class="block px-5 py-2 text-default hover:bg-nav-active/60"
          :class="c.id === conversationId && 'bg-card text-highlighted'"
        >
          <div class="truncate text-[13px]" :class="c.id === conversationId && 'font-medium'">{{ c.first_question }}</div>
          <div class="text-[11px] text-muted">{{ when(c.updated_at) }}</div>
        </NuxtLink>
        <UButton v-if="nextCursor" variant="ghost" class="mx-3 self-start" loading-auto @click="loadConversations(nextCursor)">{{ t('common.loadMore') }}</UButton>
      </template>
    </nav>

    <div class="flex min-w-0 flex-[999_1_560px] flex-col">
      <UAlert
        v-if="appsFailed"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :description="t('chat.loadFailed')"
        :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: loadApps }]"
        class="m-6"
        role="alert"
      />

      <template v-else-if="!appId">
        <UEmpty
          v-if="!apps.length"
          variant="outline"
          icon="i-lucide-message-square"
          :title="t('chat.noApps.title')"
          :description="t('chat.noApps.description')"
          class="m-6"
        />
        <div v-else class="p-6">
          <h1 class="text-xl text-highlighted">{{ t('chat.pickApp.title') }}</h1>
          <p class="mt-1 text-[13px] text-muted">{{ t('chat.pickApp.description') }}</p>
          <div class="mt-5 grid grid-cols-[repeat(auto-fill,minmax(min(280px,100%),1fr))] gap-6">
            <NuxtLink v-for="a in apps" :key="a.id" :to="`/chat/${a.id}`" class="group rounded-md border border-default bg-card p-5 shadow-card hover:border-primary">
              <div class="flex items-center gap-2">
                <span class="text-base font-medium text-highlighted group-hover:text-primary">{{ a.name }}</span>
                <UBadge v-if="!a.published" color="neutral" variant="subtle">{{ t('chat.draft') }}</UBadge>
              </div>
              <p v-if="a.description" class="mt-1 text-[13px] text-toned">{{ a.description }}</p>
            </NuxtLink>
          </div>
        </div>
      </template>

      <UAlert
        v-else-if="!app"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :description="t('chat.appNotFound')"
        :actions="[{ label: t('chat.apps'), color: 'neutral', variant: 'outline', to: '/chat' }]"
        class="m-6"
        role="alert"
      />

      <template v-else>
        <div class="flex flex-wrap items-baseline gap-3 border-b border-default bg-card px-6 py-4">
          <h1 class="min-w-0 truncate text-xl text-highlighted">{{ failure ? t('nav.chat') : title }}</h1>
          <span class="text-xs text-muted">{{ app.name }}</span>
        </div>

        <UAlert
          v-if="failure"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :description="t(failure === 'not_found' ? 'chat.conversationNotFound' : 'chat.conversationFailed')"
          :actions="failure === 'not_found'
            ? [{ label: t('chat.newConversation'), color: 'neutral', variant: 'outline', to: `/chat/${app.id}` }]
            : [{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: retry }]"
          class="m-6"
          role="alert"
        />

        <template v-else>
          <div class="flex flex-1 flex-col gap-5 p-6" aria-live="polite">
            <p v-if="!turns.length && !conversationId" class="py-6 text-center text-[13px] text-muted">{{ t('chat.empty') }}</p>
            <ChatAnswer
              v-for="(turn, i) in turns"
              :key="i"
              :turn="turn"
              :anchor="`src-${i}`"
              :admin="isAdmin"
              :suggest="i === turns.length - 1 && !composer?.busy ? composer?.ask : undefined"
            >
              <ChatFeedback v-if="turn.messageId && turn.state !== 'streaming'" :turn="turn" />
            </ChatAnswer>
          </div>
          <ChatComposer ref="composer" v-model="question" :streaming="streaming" :ask="ask" :voice-app="app.voice_input ? app.id : undefined" class="sticky bottom-0" @stop="stop" />
        </template>
      </template>
    </div>
  </div>
</template>
