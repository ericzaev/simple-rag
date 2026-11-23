<script setup lang="ts">
definePageMeta({ layout: 'admin' })

const { t } = useI18n()
useHead({ title: () => t('apps.title') })
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="text-xs text-muted">{{ t('nav.admin') }}</nav>
    <h1 class="mt-2 text-[32px] font-light leading-[1.3] text-highlighted">{{ t('apps.title') }}</h1>
    <p class="mt-2 text-[13px] text-muted">{{ t('apps.subtitle') }}</p>
    <UEmpty
      variant="outline"
      icon="i-lucide-layout-grid"
      :title="t('apps.empty.title')"
      :description="t('apps.empty.description')"
      class="mt-6"
    />
  </div>
</template>
