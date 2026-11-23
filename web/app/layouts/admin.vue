<script setup lang="ts">
import type { NavigationMenuItem } from '@nuxt/ui'

const { t } = useI18n()
const route = useRoute()

// The other sections switch on with their tickets. A Document page belongs to Knowledge Bases too.
const nav = computed<NavigationMenuItem[]>(() => [
  { label: t('nav.apps'), icon: 'i-lucide-layout-grid', to: '/apps' },
  { label: t('nav.knowledgeBases'), icon: 'i-lucide-book-open', to: '/knowledge-bases', active: /^\/(knowledge-bases|documents)(\/|$)/.test(route.path) },
  { label: t('nav.providers'), icon: 'i-lucide-server', to: '/providers' },
  { label: t('nav.users'), icon: 'i-lucide-users', to: '/users' },
])
</script>

<template>
  <UDashboardGroup unit="px" :persistent="false" class="flex-col">
    <LayoutAppHeader sidebar />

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
