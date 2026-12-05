import { ipScope } from './present'
import { applyRef } from './declared'
import { effective } from './effective'
import { appNameKey, applicationIndex, targetApplication } from './suggestions'
import type { AccessTier, Agent, AgentLink, AgentScope, AuditEvent, ClusterLink, ClusterPairConnectivity, ConsistencyStatus, DeclaredRef, DiscoveryAgent, ObserverStatus, Path, Cluster, Dependency, ExternalEndpoint, GeoHint, GeoUnlocatableReason, MachineNode, Model, Namespace, Overlay, OverlayPeer, Service, Suggestion, Tombstone } from './types'

/** What the ikhnos server returns from GET /api/v1/state. */
export interface ServerAgent {
  id: string
  orgId: string
  name: string
  clusterId?: string
  version: string
  kubernetesVersion?: string
  accessTier: AccessTier
  installedTier: AccessTier
  tierCap: AccessTier
  status: Agent['status']
  fingerprint: string
  connectingIp?: string
  /** Where the GeoIP database (when the server has one) places `connectingIp`. */
  connectingGeo?: GeoHint
  /** Set only when connectingGeo is absent because connectingIp itself could not be located at all -
   * never when it was simply not in the database. See GeoUnlocatableReason. */
  connectingGeoReason?: GeoUnlocatableReason
  certExpiresAt?: string
  lastHeartbeat?: string
  /** After this many seconds without a heartbeat the server's setting calls the agent late. */
  lateAfterSeconds: number
  requestedAt: string
  reason?: string
  connected: boolean
  /** The server holds a full set of facts from this agent, so records it no longer reports are really gone. */
  synced: boolean
  modules: { name: string; status: 'ok' | 'skipped' | 'error'; reason?: string }[]
  /** What the traffic observer says about itself; absent until a collector has reported. */
  observer?: ObserverStatus
  consistency?: ConsistencyStatus
  measuring?: number
  /** What this agent has sent since the server started. */
  link?: AgentLink
  scope?: AgentScope
  /** The agent's clock minus the server's, in milliseconds (absent when in step or not measured). */
  clockSkewMs?: number
  /** Pending agents: an older agent with no approval code, the attempts left, and when the request runs out. */
  legacyEnrollment?: boolean
  approvalAttemptsLeft?: number
  pendingExpiresAt?: string
  /** The overlay network (a VPN or mesh) this cluster's nodes say they are on, and the other clusters that share it. */
  overlay?: Overlay
  overlayPeers?: OverlayPeer[]
  /** Only for a revoked or rejected agent, and only for editors and above: what to run in the cluster to remove what is left there. */
  teardown?: Agent['teardown']
}

export interface ServerState {
  generatedAt: string
  agents: ServerAgent[]
  topology: {
    clusters: Cluster[]
    nodes: MachineNode[]
    namespaces: Namespace[]
    services: Service[]
    suggestions: Suggestion[]
    /** Seen on the wire: derived on every request, never part of the stored workspace. */
    dependencies: Dependency[]
    externalEndpoints: ExternalEndpoint[]
    /** Measured network paths between clusters and the addresses they talk to. */
    paths: Path[]
    /** Confirmed overlay/subnet network relationships between cluster pairs - derived fresh, like
     *  dependencies/externalEndpoints/paths above, never part of the stored workspace. */
    clusterLinks: ClusterLink[]
    /** The broader cluster-pair connectivity picture (tunnel/subnet/unexplained/unknown), for every
     *  cluster pair that has some relationship at all - see ClusterPairConnectivity's own doc. Derived
     *  fresh, same story as clusterLinks above. */
    clusterPairConnectivity: ClusterPairConnectivity[]
    /** The discovery agent processes themselves, one per cluster that has one - live/stale the same way
     *  clusters/nodes above are (see DiscoveryAgent's own doc), but like clusterLinks above never part of
     *  the stored workspace: a connected agent is a live fact, not a recorded one. */
    agents: DiscoveryAgent[]
  }
  auditLog: AuditEvent[]
  /** Records that disappeared from what their agents report, kept for a retention window (see Tombstone). */
  tombstones: Tombstone[]
  /** The rules the records' observation states were computed with. */
  observation?: { staleAfterSeconds: number; tombstoneRetentionDays: number }
}

/**
 * The server is written in Go, where an empty list can arrive as null and a missing one as nothing at all.
 * Fill every list the UI iterates so one absent field can never take a page down.
 */
export function normalizeServerState(s: Partial<ServerState> | null | undefined): ServerState {
  const t: Partial<ServerState['topology']> = s?.topology ?? {}
  return {
    generatedAt: s?.generatedAt ?? new Date().toISOString(),
    agents: (s?.agents ?? []).map((a) => ({ ...a, modules: a.modules ?? [], observer: a.observer ? { ...a.observer, collectors: a.observer.collectors ?? [] } : undefined })),
    auditLog: s?.auditLog ?? [],
    tombstones: s?.tombstones ?? [],
    observation: s?.observation,
    topology: {
      clusters: t.clusters ?? [],
      nodes: t.nodes ?? [],
      namespaces: t.namespaces ?? [],
      services: t.services ?? [],
      suggestions: t.suggestions ?? [],
      dependencies: t.dependencies ?? [],
      externalEndpoints: t.externalEndpoints ?? [],
      paths: t.paths ?? [],
      clusterLinks: t.clusterLinks ?? [],
      clusterPairConnectivity: t.clusterPairConnectivity ?? [],
      agents: t.agents ?? [],
    },
  }
}

type Rec = { id: string; source: string; agentId?: string; overrides?: Record<string, unknown>; deletedAt?: string }

/** Values people (or other flows) own on a record; discovery does not report them, so they must survive a merge. */
const LOCAL_KEYS = ['applicationId', 'siteId'] as const

/**
 * Bring what an agent reported into the model.
 *  - Discovered values replace the stored base values; human overrides are kept untouched.
 *  - A record an agent no longer reports is tombstoned, but only when the server has a complete
 *    picture from that agent (so an empty or restarted server never wipes anything), or the agent was
 *    revoked (its picture can only shrink from then on).
 *  - Records and settings that were typed by hand, and agents this server does not know, are left alone.
 */
/**
 * Structural equality, independent of key order: two records that describe the same values compare equal
 * even when one was just rebuilt from scratch. Used so a poll that reports unchanged data hands back the
 * *same* object/array identities it was given - otherwise every memo and effect downstream would see
 * "new" data every time, even when nothing changed (dropping dragged canvas positions, clobbering an
 * in-progress what-if scenario, wiping decider results).
 */
export function deepEqual(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false
    return a.every((x, i) => deepEqual(x, b[i]))
  }
  const ao = a as Record<string, unknown>
  const bo = b as Record<string, unknown>
  // Compare the union of both objects' keys, not just one side's: a field that is explicitly `undefined`
  // and one that was never set at all read the same way (`obj.k` is `undefined` either way), and a record
  // rebuilt via `{ ...other, overrides: e.overrides }` often ends up with an explicit `undefined` where the
  // original never had the key, which would otherwise look like a spurious change on every single merge.
  const keys = new Set([...Object.keys(ao), ...Object.keys(bo)])
  for (const k of keys) if (!deepEqual(ao[k], bo[k])) return false
  return true
}

/** True when both arrays hold the exact same items (by reference) in the same order. */
function sameItems<T>(a: T[], b: T[]): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i])
}

function mergeList<T extends Rec>(existing: T[], incoming: T[], settled: Set<string>, now: string, tweak?: (merged: T) => T, refs?: { kind: DeclaredRef['kind']; left: Record<string, DeclaredRef> }): T[] {
  const inc = new Map(incoming.map((r) => [r.id, r]))
  let changed = false
  const out = existing.map((e) => {
    const n = inc.get(e.id)
    if (n) {
      inc.delete(e.id)
      const merged: Record<string, unknown> = { ...n, overrides: e.overrides }
      const old = e as unknown as Record<string, unknown>
      for (const k of LOCAL_KEYS) if (old[k] !== undefined && merged[k] === undefined) merged[k] = old[k]
      const result = tweak ? tweak(merged as unknown as T) : (merged as unknown as T)
      if (deepEqual(result, e)) return e
      changed = true
      return result
    }
    if (e.source === 'discovered' && e.agentId && settled.has(e.agentId) && !e.deletedAt) {
      changed = true
      return { ...e, deletedAt: now }
    }
    return e
  })
  for (const n of inc.values()) {
    changed = true
    // Something a person said about this record before it was known here (a reload, another browser) lands on it now.
    const ref = refs?.left[n.id]
    const rec = ref && refs?.kind === ref.kind ? (applyRef(n as never, ref, refs.kind) as T) : { ...n }
    if (ref && refs) delete refs.left[n.id]
    out.push(tweak ? tweak(rec) : rec)
  }
  return changed ? out : existing
}

export function mergeDiscovered(m: Model, doc: ServerState): Partial<Model> {
  const now = doc.generatedAt
  const synced = new Set(doc.agents.filter((a) => a.synced && a.status === 'approved').map((a) => a.id))
  // A revoked agent never sends another picture, so the server's copy of what it reported is final: the server keeps showing it, marked
  // revoked, for its retention window (or until another agent reports the cluster), then stops. A record of that agent the server no
  // longer reports is therefore gone, exactly as one a synced agent stopped reporting is; without this it stayed here, frozen as
  // "revoked", until the page was reloaded.
  const settled = new Set([...synced, ...doc.agents.filter((a) => a.status === 'revoked').map((a) => a.id)])
  const t = doc.topology

  // The address an agent connects from is the cluster's exit address, when it is a public one.
  const exit = new Map(doc.agents.filter((a) => a.clusterId && a.connectingIp && ipScope(a.connectingIp) === 'public').map((a) => [a.clusterId as string, a.connectingIp as string]))
  const left: Record<string, DeclaredRef> = { ...m.refs }
  const ref = (kind: DeclaredRef['kind']) => ({ kind, left })
  const clusters = mergeList(m.clusters, t.clusters, settled, now, (c) => (exit.has(c.id) ? { ...c, egressIp: exit.get(c.id) } : c), ref('cluster'))
  const nodes = mergeList(m.nodes, t.nodes, settled, now, undefined, ref('node'))
  const namespaces = mergeList(m.namespaces, t.namespaces, settled, now, undefined, ref('namespace'))
  // A service its labels put in an application that exists joins it - the application of that id, or the one that
  // took the id as an alias (accepted into an application of the same name that had another id).
  const appIndex = applicationIndex(m.applications)
  const services = mergeList(m.services, t.services, settled, now, (s) => {
    const to = !s.applicationId && s.applicationHint ? appIndex.get(s.applicationHint) : undefined
    return to ? { ...s, applicationId: to } : s
  }, ref('service'))

  // Agents: server-known ones are replaced by id; local (sample) agents stay. An agent whose reported
  // fields haven't moved keeps its old object identity, and the whole list keeps its old identity when
  // nothing in it changed (see deepEqual's doc comment above).
  //
  // A revoked agent is left out of the app altogether: the person who revoked it is done with it, and every list, picker and count
  // reads this one. The server still describes it (it keeps the record to refuse the agent's identity, for the audit trail and to
  // name it in history), so it stays in `known`, which also drops a copy this browser held from before it was revoked.
  const known = new Map(doc.agents.map((a) => [a.id, a]))
  const existingAgents = new Map(m.agents.map((a) => [a.id, a]))
  const mapped: Agent[] = doc.agents.filter((a) => a.status !== 'revoked').map((a) => {
    const next: Agent = {
      id: a.id,
      orgId: a.orgId,
      name: a.name,
      clusterId: a.clusterId || undefined,
      version: a.version,
      accessTier: a.accessTier,
      status: a.status,
      fingerprint: a.fingerprint,
      connectingIp: a.connectingIp,
      connectingGeo: a.connectingGeo ?? undefined,
      connectingGeoReason: a.connectingGeoReason ?? undefined,
      certExpiresAt: a.certExpiresAt,
      lastHeartbeat: a.lastHeartbeat,
      lateAfterSeconds: a.lateAfterSeconds,
      modules: a.modules,
      kubernetesVersion: a.kubernetesVersion,
      installedTier: a.installedTier,
      tierCap: a.tierCap,
      requestedAt: a.requestedAt,
      reason: a.reason,
      connected: a.connected,
      observer: a.observer,
      consistency: a.consistency,
      measuring: a.measuring,
      link: a.link,
      scope: a.scope,
      clockSkewMs: a.clockSkewMs,
      legacyEnrollment: a.legacyEnrollment,
      approvalAttemptsLeft: a.approvalAttemptsLeft,
      pendingExpiresAt: a.pendingExpiresAt,
      overlay: a.overlay ?? undefined,
      overlayPeers: a.overlayPeers ?? [],
      teardown: a.teardown,
    }
    const old = existingAgents.get(a.id)
    return old && deepEqual(next, old) ? old : next
  })
  const nextAgents = [...m.agents.filter((a) => !known.has(a.id)), ...mapped]
  const agents = sameItems(nextAgents, m.agents) ? m.agents : nextAgents

  // Suggestions: new ones arrive open; a decision a person made is never reopened; derived
  // grouping suggestions that discovery no longer makes disappear.
  const inc = new Map(t.suggestions.map((s) => [s.id, s]))
  // A grouping is not worth asking about when every service it proposes is already shown in the application it
  // would go into (by id, alias or name, as accepting would choose: targetApplication), or a person already
  // decided about that service in a grouping of the same name - accepted or dismissed, in this suggestion or in
  // one of those discovery made per cluster before it asked once per application.
  const byId = new Map(services.map((x) => [x.id, x]))
  const decidedFor = (key: string) =>
    new Set(m.suggestions.flatMap((s) => (s.status !== 'open' && s.apply?.type === 'create-application' && appNameKey(s.apply.application.name) === key ? s.apply.serviceIds : [])))
  const nothingToDo = (s: Suggestion) => {
    const a = s.apply
    if (a?.type !== 'create-application') return false
    const target = targetApplication(m.applications, a.application)
    const decided = decidedFor(appNameKey(a.application.name))
    if (!target && decided.size === 0) return false
    return a.serviceIds.every((id) => !byId.has(id) || decided.has(id) || (!!target && effective(byId.get(id)!).applicationId === target.id))
  }
  const nextSuggestions: Suggestion[] = []
  for (const s of m.suggestions) {
    const n = inc.get(s.id)
    if (n) {
      inc.delete(s.id)
      if (s.status === 'open') {
        const updated = { ...s, title: n.title, detail: n.detail, apply: n.apply }
        nextSuggestions.push(deepEqual(updated, s) ? s : updated)
      } else {
        nextSuggestions.push(s)
      }
    } else if (s.status === 'open' && s.id.startsWith('sg-app-') && s.agentId && synced.has(s.agentId)) {
      continue
    } else if (s.status === 'open' && s.id.startsWith('sg-unk-') && doc.agents.some((a) => a.synced && a.status === 'approved')) {
      continue // a suspicion the traffic no longer supports (the cluster was onboarded, or the calls stopped)
    } else nextSuggestions.push(s)
  }
  for (const n of inc.values()) if (!nothingToDo(n)) nextSuggestions.push(n)
  const suggestions = sameItems(nextSuggestions, m.suggestions) ? m.suggestions : nextSuggestions

  // Server audit events are append-only and keyed by id.
  const have = new Set(m.auditLog.map((e) => e.id))
  const newAuditEvents = doc.auditLog.filter((e) => !have.has(e.id))
  const auditLog = newAuditEvents.length ? [...m.auditLog, ...newAuditEvents] : m.auditLog

  // `left` only ever loses keys (a declared ref lands on a record that just appeared), so an equal count means it is
  // still `m.refs`: keep that identity, which the effective-model cache and everything built on it is keyed on.
  const refs = Object.keys(left).length === Object.keys(m.refs).length ? m.refs : left
  return { clusters, nodes, namespaces, services, agents, suggestions, auditLog, refs }
}
