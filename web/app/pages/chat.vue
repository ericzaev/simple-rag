<script setup lang="ts">
definePageMeta({ layout: 'chat' })

const { t } = useI18n()
useHead({ title: () => t('chat.title') })
</script>

<template>
  <UEmpty
    variant="outline"
    icon="i-lucide-message-square"
    :title="t('chat.placeholder.title')"
    :description="t('chat.placeholder.description')"
    class="mx-auto mt-6 max-w-[640px]"
  />
</template>
