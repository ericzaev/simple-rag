<script setup lang="ts">
import type { DropdownMenuItem } from '@nuxt/ui'

// The sidebar toggle only makes sense inside the admin layout's UDashboardGroup.
defineProps<{ sidebar?: boolean }>()

const { t } = useI18n()
const user = useUser()
const api = useApi()
const route = useRoute()

// Members see only the chat tab; the admin tab is for Admins.
const tabs = computed(() => [
  { label: t('nav.chat'), to: '/chat', active: route.path.startsWith('/chat') },
  ...(user.value?.role === 'admin' ? [{ label: t('nav.admin'), to: '/apps', active: route.meta.layout === 'admin' }] : []),
])

async function logout() {
  await api.POST('/api/auth/logout')
  user.value = null
  await navigateTo('/login')
}

const profile = computed<DropdownMenuItem[][]>(() => [
  [{ label: user.value?.email, type: 'label' }],
  [{ label: t('auth.logout'), icon: 'i-lucide-log-out', onSelect: logout }],
])
</script>

<template>
  <header class="flex h-(--ui-header-height) shrink-0 items-center gap-4 bg-header px-4 sm:gap-8 sm:px-6 text-header-text">
    <UDashboardSidebarToggle v-if="sidebar" color="neutral" variant="ghost" class="lg:hidden -mx-2 text-header-text hover:bg-header-hover" />
    <NuxtLink to="/" class="flex items-center gap-3 text-header-text">
      <span class="flex size-8 items-center justify-center rounded-[6px] bg-primary text-base font-semibold text-inverted">R</span>
      <span class="whitespace-nowrap text-lg">RAG Assistant</span>
    </NuxtLink>
    <nav :aria-label="t('nav.main')" class="hidden self-stretch gap-1 sm:flex">
      <NuxtLink
        v-for="tab in tabs"
        :key="tab.to"
        :to="tab.to"
        :aria-current="tab.active ? 'page' : undefined"
        class="flex items-center px-4"
        :class="tab.active ? 'text-header-active shadow-header-active' : 'text-header-text opacity-72 hover:opacity-100'"
      >
        {{ tab.label }}
      </NuxtLink>
    </nav>
    <div class="ms-auto flex items-center gap-2">
      <LayoutLangSwitch />
      <UDropdownMenu :items="profile" :content="{ align: 'end' }">
        <UButton
          icon="i-lucide-circle-user-round"
          color="neutral"
          variant="ghost"
          class="size-11 px-0 text-header-text hover:bg-header-hover"
          :ui="{ leadingIcon: 'size-6' }"
          :aria-label="t('auth.profile')"
        />
      </UDropdownMenu>
    </div>
  </header>
</template>
