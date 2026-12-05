import { beforeEach, describe, expect, test } from 'vitest'
import { mergeDiscovered, normalizeServerState } from '@/lib/discovered'
import { applyEffective } from '@/lib/effective'
import { rehydrate, toDeclared } from '@/lib/declared'
import { normalize } from '@/lib/migrate'
import { applySuggestion, targetApplication } from '@/lib/suggestions'
import type { Application, Model, Suggestion } from '@/lib/types'
import { applyFilter } from '@/features/topology/lib/filter'
import { buildGraph, cardId, groupId } from '@/features/topology/lib/graph'
import { useRawTopology } from '@/store/topology'

// The report: "after registering my agents, the suggestions to group services under one application come once per
// cluster, and when I accept them all the services are declared and shown many times". Three clusters each run a
// "frontend" in namespace "shop"; the same path the page takes is followed: the server's state is merged
// (mergeDiscovered), every open suggestion is accepted through the store, the workspace is saved (toDeclared) and
// loaded again (normalize + rehydrate), and what the pages show is read back.

const empty = { clusters: [], nodes: [], namespaces: [], services: [], devices: [], dependencies: [], applications: [], sites: [], siteLinks: [], externalEndpoints: [], agents: [], suggestions: [], auditLog: [], savedViews: [], refs: {} } as unknown as Model
const CLUSTERS = ['c1', 'c2', 'c3']
const SHOP = 'app-shop' // the id discovery gives "shop" in this organisation (one per name)

const app = (id: string, over: Partial<Application> = {}): Application =>
  ({ id, orgId: 'o', source: 'discovered', name: 'shop', description: '', origin: 'namespace', confidence: 'low', ...over }) as Application

function grouping(id: string, appId: string, serviceIds: string[], over: Partial<Suggestion> = {}): Suggestion {
  return { id, orgId: 'o', kind: 'application', createdAt: '2026-10-01T00:00:00Z', status: 'open', title: `Group as “shop”`, detail: '', apply: { type: 'create-application', application: app(appId), serviceIds }, ...over } as Suggestion
}

/**
 * What the server reports for the three clusters. `hint` is the application each cluster's service is labelled for
 * and `suggestions` what the server proposes: before this fix, one per cluster with the cluster in its id (and, for a
 * namespace grouping, the cluster in the application's id too); now one for the whole organisation.
 */
function serverState(hint: (c: string) => string, suggestions: Suggestion[], clusters = CLUSTERS, extra: Record<string, unknown>[] = []) {
  const agents = clusters.map((c) => ({ id: 'ag-' + c, orgId: 'o', name: c, clusterId: c, version: '1', accessTier: 2, installedTier: 2, tierCap: 3, status: 'approved', fingerprint: 'f', lateAfterSeconds: 60, requestedAt: '2026-10-01T00:00:00Z', connected: true, synced: true, modules: [] }))
  const cl = clusters.map((c) => ({ id: c, orgId: 'o', source: 'discovered', agentId: 'ag-' + c, name: c, tier: 'cloud', distribution: 'k3s', version: '1', provider: '', region: '', status: 'healthy', labels: {} }))
  const services = [
    ...clusters.map((c) => ({ id: 'sv-' + c, orgId: 'o', source: 'discovered', agentId: 'ag-' + c, name: 'frontend', namespace: 'shop', clusterId: c, kind: 'Deployment', replicas: 1, readyReplicas: 1, nodeIds: [], labels: {}, applicationHint: hint(c), status: 'healthy' })),
    ...extra,
  ]
  return normalizeServerState({ generatedAt: '2026-10-01T00:00:01Z', agents: agents as never, topology: { clusters: cl, services, suggestions } as never })
}

const merged = (serviceIds = CLUSTERS.map((c) => 'sv-' + c)) => grouping('sg-app-' + SHOP, SHOP, serviceIds, { agentId: 'ag-c1' })
const perCluster = (appIdOf: (c: string) => string) => CLUSTERS.map((c) => grouping(`sg-app-${appIdOf(c)}-${c}`, appIdOf(c), ['sv-' + c], { agentId: 'ag-' + c }))

const raw = () => useRawTopology.getState() as unknown as Model
const poll = (state: ReturnType<typeof serverState>) => useRawTopology.setState(mergeDiscovered(raw(), state))
const acceptAllOpen = () => {
  for (const s of raw().suggestions.filter((x) => x.status === 'open')) useRawTopology.getState().decideSuggestion(s.id, 'accepted')
}
const shown = () => applyEffective(raw())
/** Save the workspace the way the page does, and load it back into a browser that already holds the discovered records. */
const saveAndReload = () => {
  const saved = JSON.parse(JSON.stringify(toDeclared(raw()).model))
  useRawTopology.getState().replaceAll(rehydrate(normalize(saved), raw()))
  return saved as Model
}

beforeEach(() => useRawTopology.getState().replaceAll(empty))

describe('an application found in several clusters', () => {
  test('is one suggestion; accepting it makes one application whose members are the discovered services, each in its own cluster', () => {
    const state = serverState(() => SHOP, [merged()])
    poll(state)
    expect(raw().suggestions.filter((s) => s.status === 'open').map((s) => s.id)).toEqual(['sg-app-' + SHOP])
    acceptAllOpen()
    poll(state)
    let m = shown()
    expect(m.applications.map((a) => a.id)).toEqual([SHOP])
    expect(m.services.map((s) => [s.id, s.clusterId, s.applicationId, s.source])).toEqual(CLUSTERS.map((c) => ['sv-' + c, c, SHOP, 'discovered']))

    // The workspace holds the application and what was said about each discovered service - never a copy of one.
    const saved = saveAndReload()
    expect(saved.services).toEqual([])
    expect(saved.applications.map((a) => a.id)).toEqual([SHOP])
    expect(Object.keys(saved.refs).sort()).toEqual(['sv-c1', 'sv-c2', 'sv-c3'])
    poll(state)
    m = shown()
    expect(m.applications).toHaveLength(1)
    expect(m.services.map((s) => `${s.id}@${s.clusterId}:${s.applicationId}`)).toEqual(CLUSTERS.map((c) => `sv-${c}@${c}:${SHOP}`))
  })

  test('accepted per cluster, as an older server asked, still makes one application: the second and third add to the first', () => {
    // A namespace grouping used to have the cluster in its id: three ids, one name.
    const legacy = (c: string) => `app-ns-${c}`
    const state = serverState(legacy, perCluster(legacy))
    poll(state)
    expect(raw().suggestions.filter((s) => s.status === 'open')).toHaveLength(3)
    acceptAllOpen()
    poll(state)
    const m = shown()
    expect(m.applications.map((a) => [a.id, a.name, a.aliases])).toEqual([['app-ns-c1', 'shop', ['app-ns-c2', 'app-ns-c3']]])
    expect(m.services.map((s) => s.applicationId)).toEqual(['app-ns-c1', 'app-ns-c1', 'app-ns-c1'])
    expect(saveAndReload().applications).toHaveLength(1)
  })

  test('a fourth cluster whose service is labelled for an id the application took as an alias joins it, and is not saved as a choice', () => {
    const legacy = (c: string) => `app-ns-${c}`
    poll(serverState(legacy, perCluster(legacy)))
    acceptAllOpen()
    // Later: a new cluster reports a "shop" service labelled for c3's old id.
    poll(serverState(legacy, [], [...CLUSTERS, 'c4'], [{ id: 'sv-late', orgId: 'o', source: 'discovered', agentId: 'ag-c4', name: 'cart', namespace: 'shop', clusterId: 'c4', kind: 'Deployment', replicas: 1, nodeIds: [], labels: {}, applicationHint: 'app-ns-c3', status: 'healthy' }]))
    expect(shown().services.find((s) => s.id === 'sv-late')?.applicationId).toBe('app-ns-c1')
    expect(toDeclared(raw()).model.refs['sv-late']).toBeUndefined()
  })

  test('accepting a grouping when an application of that name was made by hand adds to it', () => {
    useRawTopology.setState({ applications: [app('app-by-hand', { source: 'manual', name: 'Shop ' })] })
    const state = serverState(() => SHOP, [merged()])
    poll(state)
    acceptAllOpen()
    poll(state)
    const m = shown()
    expect(m.applications.map((a) => [a.id, a.aliases])).toEqual([['app-by-hand', [SHOP]]])
    expect(m.services.every((s) => s.applicationId === 'app-by-hand')).toBe(true)
  })

  test('a grouping already decided per cluster is not asked again once the server asks once per name', () => {
    const legacy = (c: string) => `app-ns-${c}`
    poll(serverState(legacy, perCluster(legacy)))
    const [first, second, third] = raw().suggestions.map((s) => s.id)
    useRawTopology.getState().decideSuggestion(first, 'accepted')
    useRawTopology.getState().decideSuggestion(second, 'dismissed')
    useRawTopology.getState().decideSuggestion(third, 'dismissed')
    // The upgraded server: one suggestion for "shop", with every cluster's service.
    poll(serverState(() => SHOP, [merged()]))
    expect(raw().suggestions.filter((s) => s.status === 'open')).toEqual([])
  })
})

describe('grouping under another label', () => {
  test('picking a label an application already has adds to that application, in every cluster it is picked', () => {
    const legacy = (c: string) => `app-ns-${c}`
    const sgs = perCluster(legacy).map((s) => ({ ...s, apply: { ...s.apply, alternatives: [{ name: 'storefront', origin: 'helm', confidence: 'high', signal: 'release storefront' }] } }) as Suggestion)
    poll(serverState(legacy, sgs))
    for (const s of raw().suggestions) useRawTopology.getState().applyAlternative(s.id, { name: 'storefront', origin: 'helm', confidence: 'high', signal: 'release storefront' })
    const m = shown()
    expect(m.applications.map((a) => a.name)).toEqual(['storefront'])
    expect(new Set(m.services.map((s) => s.applicationId)).size).toBe(1)
  })
})

describe('accepting is idempotent', () => {
  test('the same suggestion twice, or two that overlap, changes nothing the second time', () => {
    poll(serverState(() => SHOP, []))
    const s = merged()
    const once = { ...raw(), ...applySuggestion(raw(), s) }
    const twice = applySuggestion(once, s)
    expect(twice.applications).toBe(once.applications)
    expect(twice.services).toBe(once.services)
    // A suggestion for one cluster's part, under another id of the same name, overlaps the first: nothing to add.
    const overlap = applySuggestion(once, grouping('sg-old', 'app-ns-c2', ['sv-c2']))
    expect(overlap.services).toBe(once.services)
    expect(overlap.applications!.filter((a) => !a.deletedAt)).toHaveLength(1)
    expect(targetApplication(overlap.applications!, { id: 'app-ns-c2', name: 'x' })?.id).toBe(SHOP)
  })

  test('accepting keeps the other values a person overrode on a service', () => {
    poll(serverState(() => SHOP, []))
    useRawTopology.setState({ services: raw().services.map((w) => (w.id === 'sv-c1' ? { ...w, overrides: { sensitivity: 'confidential' } } : w)) as Model['services'] })
    const out = applySuggestion(raw(), merged())
    expect(out.services!.find((w) => w.id === 'sv-c1')?.overrides).toEqual({ sensitivity: 'confidential', applicationId: SHOP })
  })
})

describe('the topology draws each service where it runs', () => {
  test('narrowed to the application, every member is one card, inside its own cluster', () => {
    const state = serverState(() => SHOP, [merged()])
    poll(state)
    acceptAllOpen()
    poll(state)
    const m = applyFilter(shown(), { clusters: [], apps: [SHOP], kinds: [] })
    const g = buildGraph(m, { view: 'application', groupBy: 'cluster', servicesOnNodes: false, links: false })
    const cards = g.nodes.filter((n) => n.type === 'card')
    expect(cards.map((n) => [n.id, n.parentId]).sort()).toEqual(CLUSTERS.map((c) => [cardId('sv-' + c), groupId(c)]))
  })
})
