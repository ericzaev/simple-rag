<script setup lang="ts">
import type { components } from '~/types/api'

// uiux skill, Secrets: the link is shown once, read-only, with a copy button and a warning.
const props = defineProps<{ invite: components['schemas']['Invite'], email: string }>()

const { t } = useI18n()
const toast = useToast()
const when = useWhen()
const link = computed(() => location.origin + props.invite.path)
const input = useTemplateRef('input')

async function copy() {
  try {
    await navigator.clipboard.writeText(link.value)
    toast.add({ color: 'success', title: t('users.invite.copied') })
  }
  catch {
    // No clipboard API outside a secure context (plain http on a LAN): select the text for Ctrl+C.
    input.value?.textareaRef?.select()
    toast.add({ color: 'warning', title: t('users.invite.copyManually') })
  }
}
</script>

<template>
  <div class="flex flex-col gap-3">
    <UAlert
      color="warning"
      variant="subtle"
      icon="i-lucide-triangle-alert"
      :title="t('users.invite.once')"
      :description="t('users.invite.expires', { email, date: when(invite.expires_at) })"
      role="status"
    />
    <UFormField :label="t('users.invite.link')" :help="t('users.invite.readonly')">
      <UTextarea ref="input" :model-value="link" readonly autoresize :rows="1" class="w-full" @focus="($event.target as HTMLTextAreaElement).select()" />
    </UFormField>
    <div>
      <UButton icon="i-lucide-copy" variant="outline" @click="copy">{{ t('users.invite.copy') }}</UButton>
    </div>
  </div>
</template>
