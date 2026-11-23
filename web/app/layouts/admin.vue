<script setup lang="ts">
import type { DropdownMenuItem, NavigationMenuItem } from '@nuxt/ui'

const { t } = useI18n()
const user = useUser()
const api = useApi()

// Only Apps exists so far; the other sections switch on with their tickets.
const nav = computed<NavigationMenuItem[]>(() => [
  { label: t('nav.apps'), icon: 'i-lucide-layout-grid', to: '/apps' },
  { label: t('nav.knowledgeBases'), icon: 'i-lucide-book-open', disabled: true },
  { label: t('nav.providers'), icon: 'i-lucide-server', disabled: true },
  { label: t('nav.users'), icon: 'i-lucide-users', disabled: true },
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
  <UDashboardGroup unit="px" :persistent="false" class="flex-col">
    <header class="flex h-(--ui-header-height) shrink-0 items-center gap-4 bg-header px-4 sm:gap-8 sm:px-6 text-header-text">
      <UDashboardSidebarToggle color="neutral" variant="ghost" class="lg:hidden -mx-2 text-header-text hover:bg-header-hover" />
      <NuxtLink to="/apps" class="flex items-center gap-3 text-header-text">
        <span class="flex size-8 items-center justify-center rounded-[6px] bg-primary text-base font-semibold text-inverted">R</span>
        <span class="whitespace-nowrap text-lg">RAG Assistant</span>
      </NuxtLink>
      <nav :aria-label="t('nav.main')" class="hidden self-stretch sm:flex">
        <NuxtLink to="/apps" aria-current="page" class="flex items-center px-4 text-header-active shadow-header-active">
          {{ t('nav.admin') }}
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

    <div class="flex min-h-0 flex-1">
      <UDashboardSidebar
        :default-size="240"
        :ui="{ root: 'min-h-0 bg-nav border-default', body: 'px-0 py-6 sm:px-0' }"
      >
        <UNavigationMenu
          :items="nav"
          orientation="vertical"
          :aria-label="t('nav.adminSections')"
          :ui="{
            link: 'px-6 py-2 text-sm font-normal text-default before:rounded-none data-active:font-medium data-active:text-highlighted data-active:before:bg-nav-active',
            linkLeadingIcon: 'size-[18px] text-current group-data-active:text-current',
          }"
        />
      </UDashboardSidebar>

      <UDashboardPanel :ui="{ root: 'min-h-0', body: 'px-4 py-6 sm:px-9 sm:py-6' }">
        <template #body>
          <slot />
        </template>
      </UDashboardPanel>
    </div>
  </UDashboardGroup>
</template>
