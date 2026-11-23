<script setup lang="ts">
// Adds one Document list filter condition: a System Field or Metadata Field, an operator its type has,
// and a value in a control fit for that type (listDocuments `filter`). The parent shows the chips.
const props = defineProps<{ fields: MetadataField[], disabled?: boolean }>()
const emit = defineEmits<{ add: [condition: FilterCondition] }>()

const { t, locale } = useI18n()
const open = ref(false)

const all = computed(() => [
  ...systemFields.map(s => ({ ...s, label: t(`metadata.systemNames.${s.key}`), options: [] })),
  ...props.fields,
])
const keyItems = computed(() => [
  [{ type: 'label' as const, label: t('metadata.systemTitle') }, ...systemFields.map(s => ({ value: s.key, label: t(`metadata.systemNames.${s.key}`), description: s.key }))],
  ...(props.fields.length ? [[{ type: 'label' as const, label: t('knowledgeBases.tabs.metadataFields') }, ...props.fields.map(f => ({ value: f.key, label: f.label, description: f.key }))]] : []),
])

const key = ref('title')
const field = computed(() => all.value.find(f => f.key === key.value) ?? all.value[0]!)
const op = ref('contains')
const value = ref<unknown>()
watch(key, () => {
  op.value = listFilterOps[field.value.type][0]!
  value.value = undefined
})
const ops = computed(() => listFilterOps[field.value.type].map(o => ({ value: o, label: t(`documents.filter.ops.${o}`) })))
// A multi_select matches by one of its options; a boolean is chosen as yes or no.
const valueField = computed(() => {
  const f = field.value
  if (f.type === 'multi_select') return { ...f, type: 'select' as const }
  if (f.type === 'boolean') return { ...f, type: 'select' as const, options: [{ key: 'true', label: t('common.yes') }, { key: 'false', label: t('common.no') }] }
  return f
})

function add() {
  if (isBlank(value.value)) return
  const f = field.value
  const formatted = formatMetadata({ t, locale: locale.value }, valueField.value.type, value.value, valueField.value.options)
  const shown = valueField.value.type === 'text' ? `«${formatted}»` : formatted
  emit('add', { key: f.key, op: op.value, value: String(value.value), text: `${f.label} ${t(`documents.filter.ops.${op.value}`)} ${shown}` })
  value.value = undefined
  open.value = false
}
</script>

<template>
  <UPopover v-model:open="open" :content="{ align: 'end' }">
    <UButton color="neutral" variant="outline" icon="i-lucide-list-filter" :disabled="disabled">{{ t('documents.filter.add') }}</UButton>
    <template #content>
      <form class="flex w-72 flex-col gap-4 p-4" @submit.prevent="add">
        <UFormField :label="t('documents.filter.field')">
          <USelect v-model="key" :items="keyItems" class="w-full" />
        </UFormField>
        <UFormField :label="t('documents.filter.op')">
          <USelect v-model="op" :items="ops" class="w-full" />
        </UFormField>
        <UFormField :label="t('documents.filter.value')">
          <MetadataInput :key="key" v-model="value" :field="valueField" />
        </UFormField>
        <UButton type="submit" :disabled="isBlank(value)" class="self-start">{{ t('documents.filter.apply') }}</UButton>
      </form>
    </template>
  </UPopover>
</template>
