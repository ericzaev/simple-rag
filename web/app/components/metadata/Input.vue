<script setup lang="ts">
// One Metadata value's control, chosen by the field's type at runtime (nuxt skill, Forms). An absent
// value stays undefined until it is set: a boolean nobody touched is "not set", not false.
const props = defineProps<{ field: Pick<MetadataField, 'type' | 'options' | 'label'> }>()
const value = defineModel<unknown>()

const { t } = useI18n()
const items = computed(() => props.field.options.map(o => ({ value: o.key, label: o.label })))
</script>

<template>
  <UInputNumber
    v-if="field.type === 'number'"
    :model-value="typeof value === 'number' ? value : null"
    :increment="false"
    :decrement="false"
    :step-snapping="false"
    :format-options="{ useGrouping: false, maximumFractionDigits: 20 }"
    class="w-full"
    @update:model-value="value = $event"
  />
  <UInput v-else-if="field.type === 'date'" :model-value="(value as string | undefined) ?? ''" type="date" class="w-full" @update:model-value="value = $event" />
  <USelectMenu
    v-else-if="field.type === 'select'"
    :model-value="value as string | undefined"
    :items="items"
    value-key="value"
    :search-input="items.length > 7"
    clear
    placeholder="—"
    class="w-full"
    @update:model-value="value = $event ?? undefined"
  />
  <USelectMenu
    v-else-if="field.type === 'multi_select'"
    :model-value="(value as string[] | undefined) ?? []"
    :items="items"
    value-key="value"
    multiple
    :search-input="items.length > 7"
    placeholder="—"
    class="w-full"
    @update:model-value="value = $event"
  />
  <div v-else-if="field.type === 'boolean'" class="flex min-h-7 items-center gap-3">
    <USwitch
      :model-value="value === true"
      :label="value === undefined || value === null ? t('metadata.unset') : t(value ? 'common.yes' : 'common.no')"
      :ui="{ label: value === undefined || value === null ? 'text-muted font-normal' : 'font-normal' }"
      @update:model-value="value = $event"
    />
    <UButton
      v-if="value !== undefined && value !== null"
      color="neutral"
      variant="link"
      size="xs"
      class="px-0"
      :aria-label="t('metadata.clearValue', { label: field.label })"
      @click="value = undefined"
    >
      {{ t('metadata.clear') }}
    </UButton>
  </div>
  <UInput v-else :model-value="(value as string | undefined) ?? ''" autocomplete="off" class="w-full" @update:model-value="value = $event" />
</template>
