<script setup lang="ts">
const { t } = useI18n()
</script>

<template>
  <div class="flex min-h-svh flex-wrap bg-header">
    <div class="relative flex flex-[1_1_420px] flex-col justify-center gap-5 px-14 py-16 text-header-text">
      <LayoutLangSwitch class="absolute end-6 top-6" />
      <span class="flex size-14 items-center justify-center rounded-[10px] bg-primary text-[28px] font-semibold text-inverted">R</span>
      <h1 class="text-[40px] font-light leading-tight">RAG Assistant</h1>
      <p class="max-w-[420px] text-base text-header-muted">{{ t('app.tagline') }}</p>
    </div>
    <div class="flex flex-[999_1_640px] flex-wrap content-center justify-center gap-8 bg-default px-12 py-16">
      <slot />
    </div>
  </div>
</template>
