<script setup lang="ts">
definePageMeta({ layout: 'admin' })

const { t } = useI18n()
useHead({ title: () => t('apps.new') })
</script>

<template>
  <div>
    <nav :aria-label="t('nav.breadcrumb')" class="flex gap-1.5 text-xs text-muted">
      <ULink to="/apps" raw class="link">{{ t('apps.title') }}</ULink>
      <span aria-hidden="true">/</span>
      <span>{{ t('apps.new') }}</span>
    </nav>
    <div class="mt-2 flex flex-wrap items-center gap-4">
      <h1 class="text-[32px] font-light leading-[1.3] text-highlighted">{{ t('apps.new') }}</h1>
      <UButton type="submit" form="app-form" class="ms-auto">{{ t('apps.form.create') }}</UButton>
    </div>
    <p class="mt-2 text-[13px] text-muted">{{ t('apps.form.previewAfterCreate') }}</p>
    <AppsForm class="mt-6 max-w-[860px]" @saved="(a: App) => navigateTo(`/apps/${a.id}`)" />
  </div>
</template>
