export default defineNuxtConfig({
  compatibilityDate: '2026-11-01',
  ssr: false,
  modules: ['@nuxt/ui', '@nuxtjs/i18n'],
  css: ['~/assets/css/main.css'],
  fonts: { defaults: { weights: [300, 400, 500, 600], styles: ['normal'] } },
  ui: { colorMode: false },
  // Icons ship in the bundle: there is no Nitro server at runtime, and a self-hosted instance may be offline.
  icon: { provider: 'none', serverBundle: false, clientBundle: { scan: true } },
  // The Go server caches everything under /_nuxt/ forever, so skip the unhashed app manifest.
  experimental: { appManifest: false },
  i18n: {
    strategy: 'no_prefix',
    defaultLocale: 'ru',
    locales: [
      { code: 'ru', language: 'ru-RU', name: 'Русский', file: 'ru.json' },
      { code: 'en', language: 'en-US', name: 'English', file: 'en.json' },
    ],
    // ru regardless of the browser; the header switch remembers a choice of en (see app.vue).
    detectBrowserLanguage: false,
  },
  nitro: {
    devProxy: {
      '/api': { target: 'http://localhost:8080/api', changeOrigin: true },
      '/v1': { target: 'http://localhost:8080/v1', changeOrigin: true },
    },
  },
})
