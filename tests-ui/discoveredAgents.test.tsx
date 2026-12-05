import { describe, expect, test } from 'vitest'
import { mergeDiscovered, normalizeServerState, type ServerAgent } from '@/lib/discovered'
import type { Agent, Cluster, MachineNode, Model } from '@/lib/types'

const empty = { clusters: [], nodes: [], namespaces: [], services: [], devices: [], dependencies: [], applications: [], sites: [], siteLinks: [], externalEndpoints: [], agents: [], suggestions: [], tombstones: [], auditLog: [], refs: {}, declared: {}, declaredAgents: [] } as unknown as Model

const agent = (over: Partial<ServerAgent> = {}) =>
  ({ id: 'ag-1', orgId: 'o', name: 'atlas-agent', clusterId: 'c1', version: '1', accessTier: 2, installedTier: 2, tierCap: 3, status: 'approved', fingerprint: 'f', lateAfterSeconds: 60, requestedAt: '2026-10-01T00:00:00Z', connected: true, synced: true, modules: [], ...over }) as ServerAgent

describe('what the app keeps of an agent the server describes', () => {
  test('the overlay network its nodes are on, and the clusters that share it, reach the app', () => {
    const overlay = { product: 'tailscale', interface: 'tailscale0', kind: 'tun', range: '100.64.1.0/24', nodes: 2, ofNodes: 2, why: ['x'] }
    const doc = normalizeServerState({ agents: [agent({ overlay, overlayPeers: [{ clusterId: 'c2', maybe: false }] })] })
    const out = mergeDiscovered(empty, doc)
    expect(out.agents?.[0].overlay).toEqual(overlay)
    expect(out.agents?.[0].overlayPeers).toEqual([{ clusterId: 'c2', maybe: false }])
  })

  test('an agent with none has no overlay and an empty list, never undefined', () => {
    const out = mergeDiscovered(empty, normalizeServerState({ agents: [agent()] }))
    expect(out.agents?.[0].overlay).toBeUndefined()
    expect(out.agents?.[0].overlayPeers).toEqual([])
  })
})

describe('a revoked agent', () => {
  const teardown = { helm: 'helm uninstall ikhnos-agent -n ikhnos-system', secret: 'kubectl -n ikhnos-system delete secret ikhnos-agent-identity', namespaceGuessed: false, keptByController: false }
  const cluster = (over: Partial<Cluster> = {}) => ({ id: 'c1', orgId: 'o', name: 'atlas', source: 'discovered', agentId: 'ag-1', state: 'revoked', stale: true, ...over }) as Cluster
  const node = (over: Partial<MachineNode> = {}) => ({ id: 'n1', orgId: 'o', name: 'n1', clusterId: 'c1', source: 'discovered', agentId: 'ag-1', state: 'revoked', stale: true, ...over }) as MachineNode

  test('is left out of the app, beside the agents that are still listed', () => {
    const doc = normalizeServerState({ agents: [agent({ status: 'revoked', connected: false, teardown }), agent({ id: 'ag-2', name: 'other' })] })
    expect(mergeDiscovered(empty, doc).agents?.map((a) => a.id)).toEqual(['ag-2'])
  })

  test('replaces the copy this browser held from before it was revoked, rather than leaving it listed as approved', () => {
    const held = { ...empty, agents: [{ id: 'ag-1', name: 'atlas-agent', status: 'approved', modules: [] } as unknown as Agent] }
    const out = mergeDiscovered(held, normalizeServerState({ agents: [agent({ status: 'revoked', connected: false })] }))
    expect(out.agents).toEqual([])
  })

  test('a rejected enrollment is still listed, with the commands that remove what was installed', () => {
    const out = mergeDiscovered(empty, normalizeServerState({ agents: [agent({ status: 'rejected', connected: false, teardown })] }))
    expect(out.agents?.[0].status).toBe('rejected')
    expect(out.agents?.[0].teardown).toEqual(teardown)
  })

  test('what it discovered stays, marked revoked, while the server still shows it, and is gone once the server stops', () => {
    const revoked = agent({ status: 'revoked', connected: false, synced: true })
    const shown = normalizeServerState({ generatedAt: '2026-10-02T00:00:00Z', agents: [revoked], topology: { clusters: [cluster()], nodes: [node()] } as never })
    const first = mergeDiscovered(empty, shown)
    expect(first.clusters?.[0]).toMatchObject({ id: 'c1', state: 'revoked' })
    expect(first.clusters?.[0].deletedAt).toBeUndefined()
    // The retention window has passed (or another agent took the cluster): the server no longer sends the picture.
    const later = normalizeServerState({ generatedAt: '2026-10-10T00:00:00Z', agents: [revoked] })
    const second = mergeDiscovered({ ...empty, ...first } as Model, later)
    expect(second.clusters?.[0].deletedAt).toBe('2026-10-10T00:00:00Z')
    expect(second.nodes?.[0].deletedAt).toBe('2026-10-10T00:00:00Z')
  })

  test('the records of an approved agent that has not synced yet are never taken for gone', () => {
    const fresh = agent({ synced: false })
    const first = mergeDiscovered(empty, normalizeServerState({ agents: [fresh], topology: { clusters: [cluster({ state: 'live', stale: false })] } as never }))
    const second = mergeDiscovered({ ...empty, ...first } as Model, normalizeServerState({ agents: [fresh] }))
    expect(second.clusters?.[0].deletedAt).toBeUndefined()
  })
})
