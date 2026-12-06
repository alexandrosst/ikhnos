// Which services run in their cluster, and the views that leave out the ones that do not.
import type { Dependency, ExternalEndpoint, Service } from './types'

/**
 * Whether any of this workload runs in its cluster right now. The server applies the same rule (Service.Running in
 * backend/internal/model/running.go); both are checked against the shared cases in tests/running_cases.json.
 *
 * A service is NOT running when it wants no replica at all (scaled to zero, or a DaemonSet whose node selector matches no
 * node of the cluster), or when it has no ready replica AND no pod of it is on a node: no pod at all, or only pods that
 * were never scheduled (Pending, with no node).
 *
 * Everything else is running. A workload whose pods are on nodes but crash, are killed for memory or fail their readiness
 * probe runs, unhealthily: that is an outage and stays in sight with its own status. A pod with no known node but a phase
 * past Pending counts as on a node (its node may be outside the agent's scope). A ready count nobody reported counts as
 * running too: a service is never hidden for missing data.
 *
 * Why at all: people deploy the same workloads to several clusters and leave some off on purpose in some of them. Such a
 * workload is not a service of that cluster, and drawing it there makes a service that runs in one cluster look as if it
 * ran in all of them.
 */
export function isRunning(s: Pick<Service, 'replicas' | 'readyReplicas' | 'nodeIds' | 'pods'>): boolean {
  if (s.replicas === 0) return false
  if (s.readyReplicas === undefined || s.readyReplicas > 0 || s.nodeIds.length > 0) return true
  return (s.pods ?? []).some((p) => !!p.nodeId || p.phase !== 'Pending')
}

/** The sentence the Inspector shows for a service that does not run, with its counts: "No pod of it runs in this cluster (0/1 ready)". */
export const notRunningText = (s: Pick<Service, 'replicas' | 'readyReplicas'>): string =>
  s.replicas === 0 ? 'No pod of it runs in this cluster: it is scaled to zero (0 replicas wanted).' : `No pod of it runs in this cluster (${s.readyReplicas ?? 0}/${s.replicas} ready).`

/** The services to show: all of them when the person asked to see the ones that do not run, else only those that run. */
export const shownServices = <S extends Service>(services: S[], showNotRunning: boolean): S[] => (showNotRunning ? services : services.filter(isRunning))

/** How many of these services do not run, for the toggle's count and the "are hidden" hint. */
export const notRunningCount = (services: Pick<Service, 'replicas' | 'readyReplicas' | 'nodeIds' | 'pods' | 'deletedAt'>[]): number =>
  services.filter((s) => !s.deletedAt && !isRunning(s)).length

type Hideable = { services: Service[]; dependencies: Dependency[]; externalEndpoints: ExternalEndpoint[] }

/**
 * The model without the services that do not run, and with them every line to or from one (a line to nothing is never
 * drawn), and any external endpoint only those lines reached. Clusters, nodes and namespaces stay: they exist whatever
 * runs on them. The same object comes back when nothing is hidden, so a memoised view does not rebuild for nothing.
 */
export function withoutNotRunning<M extends Hideable>(m: M): M {
  const gone = new Set(m.services.filter((s) => !isRunning(s)).map((s) => s.id))
  if (gone.size === 0) return m
  const touches = (d: Dependency) => (d.fromKind === 'service' && gone.has(d.from)) || (d.toKind === 'service' && gone.has(d.to))
  const dependencies = m.dependencies.filter((d) => !touches(d))
  const stillReached = new Set(dependencies.flatMap((d) => [d.from, d.to]))
  const onlyViaGone = new Set(m.dependencies.filter(touches).flatMap((d) => [d.from, d.to]).filter((id) => !stillReached.has(id)))
  return {
    ...m,
    services: m.services.filter((s) => !gone.has(s.id)),
    dependencies,
    externalEndpoints: m.externalEndpoints.filter((e) => !onlyViaGone.has(e.id)),
  }
}
