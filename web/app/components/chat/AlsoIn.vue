<script setup lang="ts">
// The other Documents a collapsed Chunk was also found in (same text, ticket 13), each with its
// Metadata. `documents[0]` is the primary the caller already shows. Renders nothing for one Document.
// Boilerplate text can repeat across many Documents: show the first few, the rest on request. The API
// sends at most 5 Documents; the ones it cut are only counted, as "и ещё K".
const props = defineProps<{ chunk: RetrievedChunk, admin?: boolean }>()

const { t, locale } = useI18n()
const SHOWN = 3
const id = useId()
const expanded = ref(false)
const others = computed(() => props.chunk.documents.slice(1))
const hidden = computed(() => others.value.length - SHOWN)
const cut = computed(() => props.chunk.documents_total - props.chunk.documents.length)
</script>

<template>
  <div v-if="chunk.documents_total > 1" class="mt-1 text-xs text-toned">
    <span class="font-semibold">{{ t('chat.answer.alsoIn') }}</span>
    <ul :id class="flex flex-col">
      <li v-for="d in expanded ? others : others.slice(0, SHOWN)" :key="d.document_id">
        <ULink v-if="admin" :to="`/documents/${d.document_id}`" raw class="font-medium">{{ d.document_title }}</ULink>
        <span v-else class="font-medium">{{ d.document_title }}</span>
        <template v-if="d.metadata.length"> · {{ metadataLine({ t, locale }, d.metadata) }}</template>
      </li>
      <li v-if="cut > 0 && (expanded || hidden <= 0)">{{ t('chat.answer.alsoInRest', { n: cut }) }}</li>
    </ul>
    <UButton
      v-if="hidden > 0"
      variant="link"
      size="xs"
      :aria-expanded="expanded"
      :aria-controls="id"
      class="px-0 tabular-nums normal-case tracking-normal"
      @click="expanded = !expanded"
    >
      {{ expanded ? t('chat.answer.alsoInLess') : t('chat.answer.alsoInMore', { n: hidden }) }}
    </UButton>
  </div>
</template>
