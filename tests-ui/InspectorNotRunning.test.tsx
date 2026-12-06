import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, test, vi } from 'vitest'
import Inspector from '@/features/topology/components/Inspector'
import type { Cluster, Service } from '@/lib/types'

// A service hidden from the canvas because no pod of it runs in its cluster still opens in the Inspector from a direct
// link (search does not find it), and says plainly why it is not drawn. The store mocks follow Inspector.test.tsx.
const cluster = { id: 'c2', name: 'edge-2', tier: 'edge', status: 'healthy', labels: {}, source: 'discovered', orgId: 'o' } as unknown as Cluster
const service = (over: Partial<Service>) =>
  ({ id: 's1', clusterId: 'c2', name: 'gpu-worker', namespace: 'shop', kind: 'Deployment', image: 'img', replicas: 1, readyReplicas: 0, nodeIds: [], status: 'offline', labels: {}, source: 'discovered', orgId: 'o', ...over }) as Service
let services: Service[] = []
const state = () => ({ clusters: [cluster], nodes: [], namespaces: [], services, devices: [], dependencies: [], applications: [], sites: [], siteLinks: [], externalEndpoints: [], agents: [], suggestions: [] })

vi.mock('@/store/topology', () => ({
  useTopology: () => state(),
  useRawTopology: (selector: (s: unknown) => unknown) => selector({}),
  usePaths: () => ({}),
  useClusterPairConnectivity: () => [],
  useDiscoveryAgents: () => [],
}))
vi.mock('@/store/history', () => ({
  useHistoryView: (selector: (s: { at: null; snapshot: null }) => unknown) => selector({ at: null, snapshot: null }),
}))
const stableConn = () => ({ url: '', org: 'o' })
vi.mock('@/store/server', () => ({
  useServer: (selector: (s: unknown) => unknown) => selector({ info: undefined, status: 'idle', url: '', orgId: 'o', state: undefined, conn: stableConn }),
  useConn: () => ({ url: '', org: 'o' }),
}))
vi.mock('@/features/topology/components/EvidenceSection', () => ({ NeedsLook: () => null, SourcesFooter: () => null }))
vi.mock('@/features/history/components/EntityHistory', () => ({ default: () => null }))

const open = () =>
  render(
    <MemoryRouter>
      <Inspector selection={{ kind: 'service', id: 's1' }} onSelect={() => {}} onEdit={() => {}} onClose={() => {}} />
    </MemoryRouter>,
  )

describe('the Inspector of a service with no running pod', () => {
  test('opens and says no pod of it runs in this cluster, with its counts', () => {
    services = [service({ pods: [] })]
    open()
    expect(screen.getByTestId('not-running')).toHaveTextContent('No pod of it runs in this cluster (0/1 ready).')
  })
  test('says nothing of the kind for one that crashes on a node: that one runs, unhealthily', () => {
    services = [service({ nodeIds: ['n1'], restarts: 9, pods: [{ name: 'gpu-worker-x', nodeId: 'n1', phase: 'Running', ready: false }] })]
    open()
    expect(screen.getByText('gpu-worker')).toBeInTheDocument()
    expect(screen.queryByTestId('not-running')).not.toBeInTheDocument()
  })
})

describe('a service whose only pod waits to be scheduled', () => {
  test('has a pod, so it runs here as far as the page goes: no "no pod" sentence', () => {
    services = [service({ pods: [{ name: 'gpu-worker-x', phase: 'Pending', ready: false }] })]
    open()
    expect(screen.queryByTestId('not-running')).toBeNull()
  })
})
