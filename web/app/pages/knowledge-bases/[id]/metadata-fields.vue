<script setup lang="ts">
import { z } from 'zod'
import type { TableColumn } from '@nuxt/ui'

// "Поля метаданных" tab (MetadataFields mockup): the Knowledge Base's Metadata Field schema, an editor
// card beside it, and the System Fields whose keys are taken.
const props = defineProps<{ knowledgeBase: KnowledgeBase }>()

const i18n = useI18n()
const { t } = i18n
const api = useApi()
const toast = useToast()
const showError = useApiErrors()
const kbId = props.knowledgeBase.id

const fields = ref<MetadataField[]>([])
const loadFailed = ref(false)
async function load() {
  loadFailed.value = false
  try {
    const { data, error } = await api.GET('/api/knowledge-bases/{id}/metadata-fields', { params: { path: { id: kbId } } })
    if (data) return (fields.value = data.items)
    showError(error)
  }
  catch {
    // network failure: the client's onError already showed a toast
  }
  loadFailed.value = true
}
await load()

const typeLabel = (type: MetadataFieldType) => t(`metadata.types.${type}`)
const columns = computed<TableColumn<MetadataField>[]>(() => [
  { accessorKey: 'label', header: t('metadata.fields.label') },
  { accessorKey: 'key', header: t('metadata.fields.key') },
  { accessorKey: 'type', header: t('metadata.fields.type') },
  { accessorKey: 'required', header: t('metadata.fields.required') },
  { accessorKey: 'options', header: t('metadata.fields.options') },
  { id: 'actions', header: () => h('span', { class: 'sr-only' }, t('metadata.actions')) },
])
const tableUi = { th: 'bg-default px-3 py-2.5 text-xs font-semibold text-toned', td: 'px-3 py-2 text-[13px] text-default' }

// The editor: `editing` is the field being changed, or null for a new one; the card shows while `open`.
interface Option { key: string, label: string, saved: boolean }
const open = ref(false)
const editing = ref<MetadataField | null>(null)
const draft = reactive({ key: '', label: '', type: 'text' as MetadataFieldType, required: false, options: [] as Option[] })
const form = useTemplateRef('form')

function edit(f: MetadataField | null) {
  editing.value = f
  Object.assign(draft, {
    key: f?.key ?? '',
    label: f?.label ?? '',
    type: f?.type ?? 'text',
    required: f?.required ?? false,
    options: f?.options.map(o => ({ ...o, saved: true })) ?? [],
  })
  form.value?.clear()
  optErrors.value = {}
  usedBy.value = null
  open.value = true
}

// Mirrors NewMetadataField; the server stays the authority (taken keys, options).
const reserved = systemFields.map(s => s.key)
const schema = computed(() => z.object({
  key: z.string().regex(/^[a-z][a-z0-9_]*$/, t('metadata.keyFormat')).refine(k => !reserved.includes(k), t('validation.reserved')),
  label: z.string().trim().min(1, t('validation.required')),
}))
const typeItems = computed(() => metadataTypes.map(value => ({ value, label: typeLabel(value) })))

// A 409 on save: the Categories whose static filter uses a removed option.
const usedBy = ref<ModelUsage[] | null>(null)
async function save() {
  const body = {
    label: draft.label.trim(),
    type: draft.type,
    required: draft.required,
    options: hasOptions(draft.type) ? draft.options.map(o => ({ key: o.key.trim(), label: o.label.trim() })) : undefined,
  }
  const was = editing.value
  usedBy.value = null
  const { data, error } = was
    ? await api.PUT('/api/knowledge-bases/{id}/metadata-fields/{key}', { params: { path: { id: kbId, key: was.key } }, body })
    : await api.POST('/api/knowledge-bases/{id}/metadata-fields', { params: { path: { id: kbId } }, body: { ...body, key: draft.key } })
  if (data) {
    toast.add({ color: 'success', title: t(was ? 'metadata.updated' : 'metadata.created', { label: data.label }) })
    fields.value = was ? fields.value.map(f => (f.key === data.key ? data : f)) : [...fields.value, data]
    open.value = false
    return
  }
  // 409: a removed option is in a Category's static filter.
  const refusal = errorBody(error)
  if (refusal?.code === 'in_use') {
    usedBy.value = refusal.used_by ?? []
    return
  }
  const errors = fieldErrors(error)
  if (!errors) return showError(error)
  // Option errors go under their row: `options.<index>.key|label` point at it, and `options.<optkey>` `in_use` names a
  // removed option a Document still uses, which comes back into the list so the error has a row to sit under.
  optErrors.value = {}
  const rest: FieldError[] = []
  for (const e of errors) {
    const [, index, key] = e.field.match(/^options\.(?:(\d+)\.(?:key|label)|([a-z][a-z0-9_]*))$/) ?? []
    const removed = key ? was?.options.find(o => o.key === key && !draft.options.some(d => d.key === key)) : undefined
    const j = index !== undefined ? Number(index) : removed ? draft.options.push({ ...removed, saved: true }) - 1 : undefined
    if (j === undefined) {
      rest.push(e)
      continue
    }
    // A row can fail on its key and its label at once.
    optErrors.value[j] = [optErrors.value[j], fieldMessage(i18n, e)].filter(Boolean).join('; ')
  }
  form.value?.setErrors(rest.map(e => ({ name: e.field, message: fieldMessage(i18n, e) })))
}
// UFormField registers its name once, and a new option's key is typed after that: these errors are passed in directly.
const optErrors = ref<Record<number, string>>({})
function removeOption(i: number) {
  draft.options.splice(i, 1)
  optErrors.value = {}
}

// A 409 (a Category's static filter uses it) lists those Categories in the dialog.
const deleteOpen = ref(false)
async function remove() {
  const { error, response } = await api.DELETE('/api/knowledge-bases/{id}/metadata-fields/{key}', { params: { path: { id: kbId, key: editing.value!.key } } })
  return response.status === 404 ? {} : { error } // 404: already gone, which is what was asked
}
function deleted() {
  const f = editing.value!
  toast.add({ color: 'success', title: t('metadata.deleted', { label: f.label }) })
  fields.value = fields.value.filter(x => x.key !== f.key)
  open.value = false
}
</script>

<template>
  <div>
    <UAlert color="info" variant="subtle" icon="i-lucide-info" :description="t('metadata.schemaNote')" class="mt-5" role="status" />

    <div class="mt-6 flex flex-wrap items-start gap-6">
      <div class="flex min-w-0 flex-[999_1_600px] flex-col gap-4">
        <div class="flex flex-wrap items-center gap-3">
          <UButton icon="i-lucide-plus" @click="edit(null)">{{ t('metadata.add') }}</UButton>
        </div>

        <UAlert
          v-if="loadFailed"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :description="t('metadata.loadFailed')"
          :actions="[{ label: t('common.retry'), color: 'neutral', variant: 'outline', onClick: load }]"
          role="alert"
        />
        <div v-else class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
          <UTable :data="fields" :columns="columns" :ui="tableUi">
            <template #empty>
              <div class="flex flex-col items-center gap-3 py-6">
                <span class="text-muted">{{ t('metadata.empty') }}</span>
                <UButton icon="i-lucide-plus" @click="edit(null)">{{ t('metadata.add') }}</UButton>
              </div>
            </template>
            <template #key-cell="{ row }">
              <code class="rounded-md bg-quiet-bg px-1.5 py-0.5 font-mono text-xs">{{ row.original.key }}</code>
            </template>
            <template #type-cell="{ row }">{{ t(`metadata.typeNames.${row.original.type}`) }}</template>
            <template #required-cell="{ row }">
              <template v-if="row.original.required">
                <UIcon name="i-lucide-check" class="size-4 text-ok-text" aria-hidden="true" />
                <span class="sr-only">{{ t('common.yes') }}</span>
              </template>
              <span v-else class="text-muted">—</span>
            </template>
            <template #options-cell="{ row }">
              <span v-if="row.original.options.length" class="whitespace-normal">{{ row.original.options.map(o => o.label).join(', ') }}</span>
              <span v-else class="text-muted">—</span>
            </template>
            <template #actions-cell="{ row }">
              <UButton
                color="neutral"
                variant="ghost"
                icon="i-lucide-pencil"
                class="size-11 px-0"
                :aria-label="t('metadata.edit', { label: row.original.label })"
                @click="edit(row.original)"
              />
            </template>
          </UTable>
        </div>

        <div class="mt-2">
          <h2 class="text-base font-medium text-highlighted">{{ t('metadata.systemTitle') }}</h2>
          <p class="text-xs text-muted">{{ t('metadata.systemHint') }}</p>
        </div>
        <div class="min-w-0 overflow-hidden rounded-md border border-default bg-card">
          <UTable
            :data="systemFields"
            :columns="[{ accessorKey: 'key', header: t('metadata.fields.key') }, { id: 'description', header: t('metadata.description') }]"
            :ui="tableUi"
          >
            <template #key-cell="{ row }">
              <code class="rounded-md bg-quiet-bg px-1.5 py-0.5 font-mono text-xs">{{ row.original.key }}</code>
            </template>
            <template #description-cell="{ row }">{{ t(`metadata.system.${row.original.key}`) }}</template>
          </UTable>
        </div>
      </div>

      <UCard v-if="open" variant="outline" class="min-w-0 flex-[1_1_360px]">
        <template #header>
          <div class="flex w-full items-center gap-3">
            <h2 class="text-base font-medium text-highlighted">{{ editing ? t('metadata.editTitle', { label: editing.label }) : t('metadata.newTitle') }}</h2>
            <UButton color="neutral" variant="ghost" icon="i-lucide-x" class="ms-auto size-11 px-0" :aria-label="t('metadata.closeEditor')" @click="open = false" />
          </div>
        </template>
        <UForm ref="form" novalidate :schema="schema" :state="draft" class="flex flex-col gap-[18px]" @submit="save">
          <UFormField :label="t('metadata.fields.label')" name="label">
            <UInput v-model="draft.label" autocomplete="off" class="w-full" />
          </UFormField>
          <UFormField :label="t('metadata.fields.key')" name="key" :help="editing ? t('metadata.keyFixed') : t('metadata.keyHint')">
            <UInput v-model="draft.key" :readonly="!!editing" autocomplete="off" spellcheck="false" class="w-full" :ui="{ base: ['font-mono', editing && 'text-muted'] }" />
          </UFormField>
          <UFormField :label="t('metadata.fields.type')" name="type" :help="editing ? t('metadata.typeFixed') : undefined">
            <UInput v-if="editing" :model-value="typeLabel(editing.type)" readonly class="w-full" :ui="{ base: 'text-muted' }" />
            <USelect v-else v-model="draft.type" :items="typeItems" class="w-full" />
          </UFormField>
          <UFormField name="required">
            <UCheckbox v-model="draft.required" :label="t('metadata.fields.required')" />
          </UFormField>

          <UFormField v-if="hasOptions(draft.type)" name="options">
            <fieldset class="flex flex-col gap-2">
              <legend class="mb-1.5 text-xs font-semibold text-toned">{{ t('metadata.optionsLegend') }}</legend>
              <UFormField v-for="(o, i) in draft.options" :key="i" :error="optErrors[i]">
                <div @input="delete optErrors[i]" class="grid grid-cols-[120px_minmax(0,1fr)_44px] items-center gap-3">
                  <code v-if="o.saved" class="justify-self-start rounded-md bg-quiet-bg px-1.5 py-0.5 font-mono text-xs" :title="t('metadata.keyFixed')">{{ o.key }}</code>
                  <UInput v-else v-model="o.key" autocomplete="off" spellcheck="false" :placeholder="t('metadata.optionKey')" :aria-label="t('metadata.optionKey')" class="w-full font-mono" />
                  <UInput v-model="o.label" autocomplete="off" :placeholder="t('metadata.optionLabelPlaceholder')" :aria-label="t('metadata.optionLabel', { key: o.key })" class="w-full" />
                  <UButton
                    color="neutral"
                    variant="ghost"
                    icon="i-lucide-x"
                    class="size-11 px-0"
                    :aria-label="t('metadata.removeOption', { key: o.key || o.label })"
                    @click="removeOption(i)"
                  />
                </div>
              </UFormField>
              <div>
                <UButton variant="ghost" icon="i-lucide-plus" class="h-8" @click="draft.options.push({ key: '', label: '', saved: false })">{{ t('metadata.addOption') }}</UButton>
              </div>
            </fieldset>
          </UFormField>

          <ProvidersUsedBy v-if="usedBy" :title="t('metadata.optionInUse')" :used-by="usedBy" :unknown="t('metadata.inUseUnknown')" />
          <div class="flex flex-wrap gap-3">
            <UButton type="submit" loading-auto>{{ editing ? t('metadata.save') : t('metadata.create') }}</UButton>
            <UButton v-if="editing" color="error" variant="outline" @click="deleteOpen = true">{{ t('metadata.delete') }}</UButton>
          </div>
        </UForm>
      </UCard>
    </div>

    <ProvidersDeleteConfirm
      v-if="editing"
      v-model:open="deleteOpen"
      :title="t('metadata.deleteTitle', { label: editing.label })"
      :description="t('metadata.deleteBody')"
      :remove="remove"
      :unknown="t('metadata.inUseUnknown')"
      @deleted="deleted"
    />
  </div>
</template>
