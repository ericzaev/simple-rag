<script setup lang="ts">
import type { components } from '~/types/api'

// Mounted per opening (v-if in the page), so a regenerated invite link is gone once the pane closes.
const props = defineProps<{ user: User }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [user: User] }>()

const { t } = useI18n()
const api = useApi()
const me = useUser()
const showError = useApiErrors()

const role = ref(props.user.role)
const lastAdmin = ref(false)
const invite = ref<components['schemas']['Invite'] | null>(null)
const confirmOpen = ref(false)
const roles = useRoleItems()

async function patch(body: components['schemas']['UserPatch']) {
  lastAdmin.value = false
  const { data, error } = await api.PATCH('/api/users/{id}', { params: { path: { id: props.user.id } }, body })
  if (!data) {
    if (errorBody(error)?.code === 'last_admin') lastAdmin.value = true
    else showError(error)
    return
  }
  emit('saved', data)
}

async function deactivate() {
  await patch({ status: 'deactivated' })
  confirmOpen.value = false
}

async function regenerate() {
  const { data, error } = await api.POST('/api/users/{id}/invite', { params: { path: { id: props.user.id } } })
  if (data) invite.value = data
  else showError(error)
}
</script>

<template>
  <USlideover v-model:open="open" :title="user.email" :description="t('users.edit.description')">
    <template #body>
      <div class="flex flex-col gap-6">
        <div class="flex gap-2">
          <UBadge v-bind="roleBadge[user.role]">{{ t(`users.role.${user.role}`) }}</UBadge>
          <UBadge v-bind="statusBadge[user.status]">{{ t(`users.status.${user.status}`) }}</UBadge>
        </div>

        <UAlert
          v-if="lastAdmin"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :title="t('errors.last_admin')"
          :description="t('users.edit.lastAdminHint')"
          role="alert"
        />

        <section class="flex flex-col gap-4">
          <URadioGroup v-model="role" :legend="t('users.fields.role')" :items="roles" />
          <div>
            <UButton :disabled="role === user.role" loading-auto @click="patch({ role })">{{ t('users.edit.saveRole') }}</UButton>
          </div>
        </section>

        <USeparator />

        <section class="flex flex-col gap-3">
          <h3 class="text-xs font-semibold text-toned">{{ t('users.fields.status') }}</h3>
          <template v-if="user.status === 'deactivated'">
            <p class="text-[13px] text-muted">{{ t('users.edit.deactivatedHint') }}</p>
            <div>
              <UButton variant="outline" loading-auto @click="patch({ status: 'active' })">{{ t('users.edit.activate') }}</UButton>
            </div>
          </template>
          <template v-else>
            <p class="text-[13px] text-muted">{{ t('users.edit.deactivateHint') }}</p>
            <div>
              <UButton color="error" variant="outline" @click="confirmOpen = true">{{ t('users.edit.deactivate') }}</UButton>
            </div>
          </template>
        </section>

        <template v-if="user.status === 'invited'">
          <USeparator />
          <section class="flex flex-col gap-3">
            <h3 class="text-xs font-semibold text-toned">{{ t('users.invite.title') }}</h3>
            <p class="text-[13px] text-muted">{{ t('users.invite.regenerateHint') }}</p>
            <div>
              <UButton variant="outline" icon="i-lucide-link" loading-auto @click="regenerate">{{ t('users.invite.regenerate') }}</UButton>
            </div>
            <UsersInviteLink v-if="invite" :invite="invite" :email="user.email" />
          </section>
        </template>
      </div>

      <UModal
        v-model:open="confirmOpen"
        :title="t('users.deactivate.title', { email: user.email })"
        :description="user.id === me?.id ? t('users.deactivate.self') : t('users.deactivate.body')"
      >
        <template #footer>
          <div class="flex w-full justify-end gap-2">
            <UButton color="neutral" variant="outline" @click="confirmOpen = false">{{ t('common.cancel') }}</UButton>
            <UButton color="error" loading-auto @click="deactivate">{{ t('users.edit.deactivate') }}</UButton>
          </div>
        </template>
      </UModal>
    </template>
  </USlideover>
</template>
