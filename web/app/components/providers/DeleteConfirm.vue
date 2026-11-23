<script setup lang="ts">
// uiux skill, Destructive actions: names the object and what goes with it. A 409 in_use lists the users.
const props = defineProps<{ title: string, description: string, remove: () => Promise<{ error?: unknown }> }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ deleted: [] }>()

const { t, te } = useI18n()
const showError = useApiErrors()
const usedBy = ref<ModelUsage[] | null>(null)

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

const kind = (k: string) => (te(`providers.usedKind.${k}`) ? t(`providers.usedKind.${k}`) : k)
</script>

<template>
  <UModal v-model:open="open" :title="title" :description="description">
    <template v-if="usedBy" #body>
      <UAlert color="error" variant="subtle" icon="i-lucide-circle-alert" :title="t('providers.inUse.title')" role="alert">
        <template #description>
          <ul v-if="usedBy.length" class="list-disc ps-4">
            <li v-for="u in usedBy" :key="u.id">{{ kind(u.kind) }} «{{ u.name }}»</li>
          </ul>
          <span v-else>{{ t('providers.inUse.unknown') }}</span>
        </template>
      </UAlert>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="outline" @click="open = false">{{ t('common.cancel') }}</UButton>
        <UButton color="error" :disabled="!!usedBy" loading-auto @click="confirm">{{ t('common.delete') }}</UButton>
      </div>
    </template>
  </UModal>
</template>
