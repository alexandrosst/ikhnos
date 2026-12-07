import { readFileSync } from 'node:fs'
import { describe, expect, test } from 'vitest'
import { scoped, type Conn } from '@/lib/api'

const c = { url: '', org: 'org-1' } as Conn

// The server's route table: "<guard>\t<METHOD> <path>" per line (backend/internal/server/testdata/routes.txt, pinned by a server test).
const routes = readFileSync('backend/internal/server/testdata/routes.txt', 'utf8')
  .split('\n')
  .map((l) => l.split('\t'))
  .filter((f) => f.length === 2 && f[1].includes(' /api/v1/'))
  .map(([guard, r]) => ({ guard, path: r.split(' ')[1].replace(/\{org\}/g, 'org-1').replace(/\{[^}]+\}/g, 'x') }))

describe('scoped', () => {
  test('puts the organisation in the path of per-organisation routes, FUSION switch and retention included', () => {
    expect(scoped(c, '/api/v1/fusion')).toBe('/api/v1/orgs/org-1/fusion')
    expect(scoped(c, '/api/v1/fusion/retention')).toBe('/api/v1/orgs/org-1/fusion/retention')
    expect(scoped(c, '/api/v1/fusion/tokens')).toBe('/api/v1/orgs/org-1/fusion/tokens')
  })

  test('leaves the FUSION data API where the server serves it, with no organisation', () => {
    expect(scoped(c, '/api/v1/fusion/applications?from=now-24h')).toBe('/api/v1/fusion/applications?from=now-24h')
    expect(scoped(c, '/api/v1/fusion/services?from=now-24h')).toBe('/api/v1/fusion/services?from=now-24h')
    expect(scoped(c, '/api/v1/fusion/metrics/catalogue?from=now-24h')).toBe('/api/v1/fusion/metrics/catalogue?from=now-24h')
  })

  // A data route the page calls but scoped() sends under /orgs/ reaches nothing (a bare 404): every FUSION route the server serves
  // without an organisation must stay so, and every one it serves per organisation must get it.
  test('agrees with the server’s route table for every FUSION route', () => {
    const fusion = routes.filter((r) => r.path.includes('/fusion'))
    expect(fusion.length).toBeGreaterThan(20)
    for (const r of fusion) {
      if (r.path.startsWith('/api/v1/orgs/org-1/')) {
        expect(scoped(c, r.path.replace('/api/v1/orgs/org-1/', '/api/v1/')), r.path).toBe(r.path)
      } else {
        expect(scoped(c, r.path), r.path).toBe(r.path)
      }
    }
  })
})
