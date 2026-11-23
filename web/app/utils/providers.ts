import type { ConnectionTestResult } from '~/composables/useApi'

// Why a connection test failed: the upstream status when it answered, else the server's reason.
export const testReason = (r: ConnectionTestResult) =>
  [r.status && `HTTP ${r.status}`, r.message].filter(Boolean).join(': ')

// The server drops trailing "/" from base_url; compare the same way.
const bare = (u: string) => u.trim().replace(/\/+$/, '')
export const sameUrl = (a: string, b: string) => bare(a) === bare(b)

export const MB = 1024 * 1024
