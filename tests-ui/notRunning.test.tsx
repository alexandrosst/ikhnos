import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import CommandPalette from '@/components/CommandPalette'
import FilterMenu from '@/features/topology/components/FilterMenu'
import ApplicationsPage from '@/features/topology/ApplicationsPage'
import ClustersPage from '@/features/topology/ClustersPage'
import ServicesPage from '@/features/topology/ServicesPage'
import type { Application, Cluster, Service } from '@/lib/types'
import { useShowNotRunning } from '@/store/running'

// The same workload deployed to two clusters, left off on purpose in the second (its only pod is never scheduled there),
// next to one that crashes on a node in the second: the first must disappear from edge-2 by default, the second never.
const cl = (id: string, name: string) => ({ id, name, tier: 'edge', source: 'discovered', state: 'live', orgId: 'o', status: 'healthy', labels: {} }) as unknown as Cluster
const svc = (id: string, clusterId: string, name: string, over: Partial<Service> = {}) =>
  ({ id, clusterId, name, namespace: 'shop', kind: 'Deployment', image: 'img', replicas: 1, readyReplicas: 1, nodeIds: ['n1'], status: 'healthy', labels: {}, source: 'discovered', state: 'live', orgId: 'o', applicationId: 'app-shop', ...over }) as Service
const services = [
  svc('gpu-1', 'c1', 'gpu-worker'),
  svc('gpu-2', 'c2', 'gpu-worker', { readyReplicas: 0, nodeIds: [], status: 'offline', pods: [{ name: 'gpu-worker-x', phase: 'Pending', ready: false }] }),
  svc('crashy-2', 'c2', 'crashy', { readyReplicas: 0, status: 'offline', restarts: 12, pods: [{ name: 'crashy-x', nodeId: 'n1', phase: 'Running', ready: false }] }),
]
const topologyState = {
  clusters: [cl('c1', 'edge-1'), cl('c2', 'edge-2')],
  nodes: [],
  namespaces: [],
  services,
  devices: [],
  dependencies: [],
  applications: [{ id: 'app-shop', name: 'shop', origin: 'helm', source: 'discovered', orgId: 'o' } as unknown as Application],
  sites: [],
  siteLinks: [],
  externalEndpoints: [],
  agents: [],
  suggestions: [],
  deleteService: vi.fn(),
  deleteCluster: vi.fn(),
  deleteApplication: vi.fn(),
}

vi.mock('@/store/topology', () => ({
  useTopology: (selector?: (s: unknown) => unknown) => (selector ? selector(topologyState) : topologyState),
  useRawTopology: (selector: (s: unknown) => unknown) => selector(topologyState),
}))
vi.mock('@/store/server', () => ({
  useServer: (selector: (s: unknown) => unknown) => selector({ status: 'connected', conn: () => undefined, state: undefined }),
}))
vi.mock('@/store/rowEvidence', () => ({ useWeakValue: () => () => undefined }))
vi.mock('@/components/Observations', () => ({ GoneRecords: () => null }))
vi.mock('@/lib/usePlacement', () => ({ useAutoPlaceClusters: () => {}, usePlacementSuggestions: () => ({ byCluster: new Map() }) }))

const inRouter = (ui: React.ReactNode) => render(<MemoryRouter>{ui}</MemoryRouter>)

beforeEach(() => {
  localStorage.clear()
  act(() => useShowNotRunning.getState().setShow(false))
})

describe('services with no running pods', () => {
  test('the Services table leaves them out, says so, and the toggle brings them back and is remembered', async () => {
    const user = userEvent.setup()
    inRouter(<ServicesPage />)
    const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('cell')[0].textContent)
    // Crashing on a node is running, unhealthily: an outage stays in sight.
    expect(names().filter((n) => n?.startsWith('gpu-worker'))).toHaveLength(1)
    expect(names().some((n) => n?.startsWith('crashy'))).toBe(true)
    expect(screen.getByTestId('not-running-hint')).toHaveTextContent('1 service with no running pods is hidden.')

    await user.click(screen.getByTestId('filter-not-running'))
    expect(names().filter((n) => n?.startsWith('gpu-worker'))).toHaveLength(2)
    expect(screen.queryByTestId('not-running-hint')).not.toBeInTheDocument()
    expect(localStorage.getItem('ikhnos:show-not-running')).toBe('1')
  })

  test('the hint can show them too', async () => {
    const user = userEvent.setup()
    inRouter(<ServicesPage />)
    await user.click(screen.getByTestId('not-running-show'))
    expect(useShowNotRunning.getState().show).toBe(true)
  })

  test('a cluster counts only the services that run there', () => {
    inRouter(<ClustersPage />)
    const row = (name: string) => screen.getByText(name).closest('tr') as HTMLElement
    const servicesCell = (name: string) => {
      const col = screen.getAllByRole('columnheader').findIndex((h) => h.textContent === 'Services')
      return within(row(name)).getAllByRole('cell')[col].textContent
    }
    expect(servicesCell('edge-1')).toBe('1')
    expect(servicesCell('edge-2')).toBe('1') // crashy only
    act(() => useShowNotRunning.getState().setShow(true))
    expect(servicesCell('edge-2')).toBe('2')
  })

  test('an application does not span a cluster where its member does not run, though the member stays its own', () => {
    inRouter(<ApplicationsPage />)
    const row = screen.getByText('shop').closest('tr') as HTMLElement
    expect(within(row).getByText('2')).toBeInTheDocument() // gpu-worker in edge-1, crashy in edge-2
    act(() => useShowNotRunning.getState().setShow(true))
    expect(within(row).getByText('3')).toBeInTheDocument()
    expect(topologyState.services.filter((s) => s.applicationId === 'app-shop')).toHaveLength(3)
  })

  test('search does not find the copy that does not run, unless they are shown', async () => {
    const user = userEvent.setup()
    inRouter(<CommandPalette open onClose={() => {}} />)
    await user.type(screen.getByRole('combobox'), 'gpu-worker')
    expect(screen.getAllByRole('option')).toHaveLength(1)
    expect(screen.getByRole('option')).toHaveTextContent('edge-1')
    act(() => useShowNotRunning.getState().setShow(true))
    expect(screen.getAllByRole('option')).toHaveLength(2)
  })

  test('the topology filter offers the toggle with the count', async () => {
    const user = userEvent.setup()
    render(<FilterMenu open onOpenChange={() => {}} filter={{ clusters: [], apps: [], kinds: [] }} clusters={[]} applications={[]} onChange={() => {}} notRunning={3} />)
    expect(screen.getByText('Show services with no running pods (3)')).toBeInTheDocument()
    await user.click(screen.getByTestId('filter-not-running'))
    expect(useShowNotRunning.getState().show).toBe(true)
  })
})
