// Embedding Models for pickers and labels. A Model carries only its provider id, so the name comes from the providers list.
export function useEmbeddingModels() {
  const api = useApi()
  const models = ref<Model[]>([])
  const providers = ref<Provider[]>([])
  async function load() {
    try {
      const [m, p] = await Promise.all([api.GET('/api/models', { params: { query: { type: 'embedding' } } }), api.GET('/api/providers')])
      models.value = m.data?.items ?? []
      providers.value = p.data?.items ?? []
    }
    catch {
      // network failure: the client's onError already showed a toast; labels fall back to "—"
    }
  }
  const find = (id: string) => models.value.find(m => m.id === id)
  const providerName = (m: Model) => providers.value.find(p => p.id === m.provider_id)?.name
  const label = (m?: Model) => (m ? [m.name, providerName(m)].filter(Boolean).join(' · ') : '—')
  return { models, load, find, label }
}
