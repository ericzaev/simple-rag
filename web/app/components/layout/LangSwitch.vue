<script setup lang="ts">
const { locale, setLocale, t } = useI18n()
const next = computed(() => (locale.value === 'ru' ? 'en' : 'ru'))
</script>

<template>
  <UButton
    variant="outline"
    color="neutral"
    class="h-9 px-3 bg-transparent text-header-text ring-header-line hover:bg-header-hover"
    :aria-label="t('lang.switchTo', { lang: next.toUpperCase() })"
    @click="setLocale(next)"
  >
    {{ locale.toUpperCase() }}
  </UButton>
</template>
