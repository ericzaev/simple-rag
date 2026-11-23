// The Metadata Fields of some Knowledge Bases, each loaded once per component as its id appears, so
// Category filters and traces can name fields by label. `fieldsOf(ids)` merges them by key (first wins); all by default.
export function useMetadataFields(kbIds: MaybeRefOrGetter<string[]>) {
  const api = useApi()
  const byKb = reactive<Record<string, MetadataField[]>>({})
  watch(() => toValue(kbIds), (ids) => {
    for (const id of ids) {
      if (id in byKb) continue
      byKb[id] = []
      api.GET('/api/knowledge-bases/{id}/metadata-fields', { params: { path: { id } } })
        // On failure (onError toasted) the next change of ids tries again; meanwhile conditions show keys.
        .then(r => (r.data ? (byKb[id] = r.data.items) : delete byKb[id]))
        .catch(() => delete byKb[id])
    }
  }, { immediate: true })
  return (ids: string[] = toValue(kbIds)) => {
    const seen = new Map<string, MetadataField>()
    for (const f of ids.flatMap(id => byKb[id] ?? [])) if (!seen.has(f.key)) seen.set(f.key, f)
    return [...seen.values()]
  }
}
