<script setup lang="ts">
// The Metadata form, built at runtime from the Knowledge Base's Metadata Field schema (nuxt skill, Forms).
// Each field is named `metadata.<key>`, the path of its 422 errors, so the enclosing UForm shows them under it.
defineProps<{ fields: MetadataField[], state: Record<string, unknown> }>()
</script>

<template>
  <UFormField v-for="f in fields" :key="f.key" :label="f.label" :hint="f.key" :name="`metadata.${f.key}`" :required="f.required">
    <MetadataInput v-model="state[f.key]" :field="f" />
  </UFormField>
</template>
