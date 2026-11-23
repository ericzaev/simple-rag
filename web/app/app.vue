<script setup lang="ts">
import * as locales from '@nuxt/ui/locale'

const { locale, setLocale } = useI18n()
const lang = useCookie<'ru' | 'en'>('lang', { maxAge: 60 * 60 * 24 * 365 })
if (lang.value === 'en') await setLocale('en')
watch(locale, l => (lang.value = l))
useHead({
  htmlAttrs: { lang: locale },
  titleTemplate: title => (title ? `${title} · RAG Assistant` : 'RAG Assistant'),
})
</script>

<template>
  <UApp :locale="locales[locale]">
    <NuxtLayout>
      <NuxtPage />
    </NuxtLayout>
  </UApp>
</template>
