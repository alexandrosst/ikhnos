import { extrasOf } from '@/lib/consent'
import type { AddressCandidate, Agent } from '@/lib/types'

/** What the reach-FUSION wizard decides without drawing anything: which clusters can try the addresses, and which address is chosen
 *  before the person picks one. */

/** A cluster other than the server's whose agent could try the addresses: `canTest` when its connection timing is installed, on and not
 *  paused, and it is connected (a test is a connection timing, which the agent makes on the server's behalf). */
export interface Tester {
  agentId: string
  cluster: string
  canTest: boolean
}

/** The other clusters, as Testers: every approved agent outside the server's own cluster (`serverCluster`), in name order. */
export function testersOf(agents: Agent[], rawAgents: readonly unknown[] | undefined, clusterName: (id: string) => string | undefined, serverCluster: string | undefined): Tester[] {
  return agents
    .filter((a) => a.status === 'approved' && a.clusterId && a.clusterId !== serverCluster)
    .map((a) => {
      const m = extrasOf(rawAgents, a.id).diagnostics?.collectors.find((c) => c.name === 'measure')
      return { agentId: a.id, cluster: clusterName(a.clusterId!) ?? a.name, canTest: !!m?.configured && m.enabled && !m.pausedByServer && a.connected !== false }
    })
    .sort((x, y) => x.cluster.localeCompare(y.cluster))
}

/** The address chosen before the person picks one: the one recorded, else the only one found, else the only one a test from another
 *  cluster reached. With several and nothing to tell them apart nothing is chosen: the first in the list is a guess (a mesh address,
 *  say, that a cluster off the mesh cannot reach), and a guess saved quietly is worse than a choice asked for. */
export function initialAddress(recorded: string | undefined, discovered: AddressCandidate[], reached: (address: string) => boolean): string {
  if (recorded) return recorded
  if (discovered.length === 1) return discovered[0].address
  const ok = discovered.filter((x) => reached(x.address))
  return ok.length === 1 ? ok[0].address : ''
}

