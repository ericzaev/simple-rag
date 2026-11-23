<script setup lang="ts">
// uiux skill, Destructive actions: names the object and what goes with it. A 409 in_use lists the users.
// `unknown`: what to say when the server names none (default: about a Model).
const props = defineProps<{ title: string, description: string, remove: () => Promise<{ error?: unknown }>, unknown?: string }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ deleted: [] }>()

const { t } = useI18n()
const showError = useApiErrors()
const usedBy = ref<ModelUsage[] | null>(null)
// Reopened later, the refusal may no longer hold.
watch(open, o => o && (usedBy.value = null))

async function confirm() {
  usedBy.value = null
  const { error } = await props.remove()
  if (!error) {
    emit('deleted')
    open.value = false
    return
  }
  const body = errorBody(error)
  if (body?.code === 'in_use') usedBy.value = body.used_by ?? []
  else showError(error)
}
</script>

<template>
  <UModal v-model:open="open" :title="title" :description="description">
    <template v-if="usedBy" #body>
      <ProvidersUsedBy :title="t('providers.inUse.title')" :used-by="usedBy" :unknown="unknown ?? t('providers.inUse.unknown')" />
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="outline" @click="open = false">{{ t('common.cancel') }}</UButton>
        <UButton color="error" :disabled="!!usedBy" loading-auto @click="confirm">{{ t('common.delete') }}</UButton>
      </div>
    </template>
  </UModal>
</template>
