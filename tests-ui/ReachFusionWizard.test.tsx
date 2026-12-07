import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ReachFusionWizard from '@/features/pipeline/components/operators/ReachFusionWizard'
import type { FusionStatus } from '@/lib/api'
import type { AddressCandidates, RegionalOperator } from '@/lib/types'

const candidates = vi.fn(async (..._a: unknown[]): Promise<AddressCandidates> => ({ found: false, candidates: [] }))
const setCluster = vi.fn(async (..._a: unknown[]): Promise<{ clusterId: string }> => ({ clusterId: '' }))
const setExposure = vi.fn(async (..._a: unknown[]): Promise<FusionStatus> => ({}) as FusionStatus)

const connFn = () => ({ url: '', org: 'o' })
// The other clusters: their agents as the topology has them, and as the server reports them to an administrator (with diagnostics).
let topology: { agents: unknown[]; clusters: unknown[] } = { agents: [], clusters: [] }
let rawAgents: unknown[] = []
vi.mock('@/store/server', () => ({
  useServer: (selector?: (s: { conn: typeof connFn; state: { agents: unknown[] } }) => unknown) => {
    const state = { conn: connFn, state: { agents: rawAgents } }
    return selector ? selector(state) : state
  },
}))
vi.mock('@/store/topology', () => ({ useTopology: () => topology }))
const startTests = vi.fn(async (_c: unknown, _agent: string, addresses: string[]) => ({ tests: addresses.map((a) => ({ id: a, address: a, state: 'pending', created: '2026-12-07T10:00:00Z' })) }))
const readTests = vi.fn(async (..._a: unknown[]) => ({ tests: [] as unknown[] }))
const setAddress = vi.fn(async (..._a: unknown[]) => ({}) as RegionalOperator)
vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return { ...actual, api: { ...actual.api, operatorAddressCandidates: (...a: unknown[]) => candidates(...a), setServerCluster: (...a: unknown[]) => setCluster(...a), setFusionExposure: (...a: unknown[]) => setExposure(...a), startAddressTests: (...a: unknown[]) => startTests(...(a as [unknown, string, string[]])), addressTests: (...a: unknown[]) => readTests(...a), setOperatorAddress: (...a: unknown[]) => setAddress(...a) } }
})

const op = { id: 'op-central', name: 'Central (FUSION)' } as RegionalOperator
type Central = NonNullable<FusionStatus['central']>
const centralDoc = (over: Partial<Central> = {}): Central => ({ operatorId: 'op-central', endpoint: 'ikhnos-fusion-central.ikhnos.svc:4317', exposed: false, exists: true, service: 'ikhnos-fusion-central', namespace: 'ikhnos', canExpose: true, serviceType: 'NodePort', ...over })
const open = (central: Central = centralDoc()) => render(<MemoryRouter><ReachFusionWizard operator={op} central={central} onClose={() => {}} onDone={() => {}} /></MemoryRouter>)
const lb = { id: 'load-balancer|203.0.113.9:4317', address: '203.0.113.9:4317', kind: 'load-balancer' as const, source: 'The address the load balancer gave the Service.' }
const np = { id: 'node-port|10.20.0.14:31317', address: '10.20.0.14:31317', kind: 'node-port' as const, source: 'Node n1.', node: 'n1' }

beforeEach(() => {
  topology = { agents: [], clusters: [] }
  rawAgents = []
  startTests.mockClear()
  readTests.mockReset()
  readTests.mockResolvedValue({ tests: [] })
  setAddress.mockClear()
  candidates.mockReset()
  setCluster.mockReset()
  setCluster.mockResolvedValue({ clusterId: '' })
  setExposure.mockReset()
})
afterEach(cleanup)

describe('opening the gateway', () => {
  it('says why it could not, and unfolds the kubectl command that still works', async () => {
    const { ApiError } = await import('@/lib/api')
    setExposure.mockRejectedValue(new ApiError(409, 'This server is not allowed to change FUSION’s gateway yet: upgrade the server chart'))
    candidates.mockResolvedValue({ found: true, candidates: [], expose: { service: 's', namespace: 'n', value: 'fusion.central.service.type', commands: { nodePort: 'kubectl patch np', loadBalancer: 'kubectl patch lb' } } })
    open(centralDoc({ serviceType: 'ClusterIP' }))
    await screen.findByTestId('reach-fusion-by-hand-command')
    expect(screen.getByTestId('reach-fusion-by-hand')).not.toHaveAttribute('open')
    await userEvent.click(screen.getByTestId('reach-fusion-open-port'))
    expect(await screen.findByText(/upgrade the server chart/)).toBeInTheDocument()
    expect(screen.getByTestId('reach-fusion-by-hand')).toHaveAttribute('open')
    expect(screen.getByTestId('reach-fusion-step-open')).toBeInTheDocument()
  })

  it('goes straight on when the type chosen is the one already open', async () => {
    candidates.mockResolvedValue({ found: true, candidates: [np] })
    open(centralDoc({ serviceType: 'NodePort' }))
    expect(await screen.findByTestId('reach-fusion-candidate')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Back' }))
    expect(screen.getByTestId('reach-fusion-type-NodePort')).toHaveTextContent('Open now')
    await userEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(setExposure).not.toHaveBeenCalled()
    expect(await screen.findByTestId('reach-fusion-step-address')).toBeInTheDocument()
  })

  it('waits for the load balancer and says what to do if it never comes', async () => {
    candidates.mockResolvedValue({ found: true, candidates: [] })
    open(centralDoc({ serviceType: 'LoadBalancer' }))
    expect(await screen.findByTestId('reach-fusion-lb-waiting')).toHaveTextContent('pick Node port')
  })
})

describe('the address step says which cluster the server runs in', () => {
  it('marks the cluster the server runs in, says how it knows, and lets it be changed', async () => {
    candidates.mockResolvedValue({
      found: true,
      hostClusterId: 'cl-1',
      hostClusterName: 'nuc-edge',
      candidates: [lb],
      serverCluster: { state: 'known', source: 'install', clusterId: 'cl-1', options: [{ id: 'cl-1', name: 'nuc-edge' }, { id: 'cl-2', name: 'patras-edge' }] },
    })
    open()
    expect((await screen.findByTestId('reach-fusion-server-cluster-pill')).textContent).toBe('Where the server runs')
    expect(screen.getByTestId('reach-fusion-server-cluster')).toHaveTextContent('runs in nuc-edge from its install')
    await userEvent.click(screen.getByTestId('reach-fusion-server-cluster-change'))
    await userEvent.click(screen.getByTestId('reach-fusion-server-cluster-save'))
    // Nothing chosen in the list: the server is asked to work it out again.
    expect(setCluster).toHaveBeenCalledWith(expect.anything(), 'op-central', '')
    await waitFor(() => expect(candidates).toHaveBeenCalledTimes(2))
  })

  it('asks to connect the cluster when it has no agent, instead of a sentence about hints', async () => {
    candidates.mockResolvedValue({
      found: true,
      candidates: [lb],
      hints: ['The server does not know which cluster FUSION’s gateway runs in, or that cluster has no agent, so …'],
      serverCluster: { state: 'noAgent', source: 'install', clusterId: 'cl-9' },
    })
    open()
    const card = await screen.findByTestId('reach-fusion-server-cluster')
    expect(card).toHaveTextContent("The server's cluster has no agent")
    expect(screen.getByTestId('reach-fusion-server-cluster-connect')).toBeTruthy()
    expect(screen.queryByTestId('reach-fusion-hint')).toBeNull()
  })

  it('says the nodes come from the server’s own node probes when no agent is there', async () => {
    candidates.mockResolvedValue({ found: true, candidates: [lb], serverCluster: { state: 'known', source: 'probe', nodes: 'probe' } })
    open()
    const card = await screen.findByTestId('reach-fusion-server-cluster')
    expect(card).toHaveAttribute('data-state', 'known')
    expect(card).toHaveTextContent('because its own node probes report from it')
    expect(screen.queryByTestId('reach-fusion-server-cluster-connect')).toBeNull()
  })

  it('asks which cluster the server is in when nothing could say, and saves the choice', async () => {
    candidates.mockResolvedValue({ found: false, candidates: [lb], serverCluster: { state: 'unknown', options: [{ id: 'cl-1', name: 'nuc-edge' }, { id: 'cl-2', name: 'patras-edge' }] } })
    open()
    const card = await screen.findByTestId('reach-fusion-server-cluster')
    expect(card).toHaveTextContent('Which cluster is the server in?')
    expect(screen.getByTestId('reach-fusion-server-cluster-save')).toBeDisabled()
    await userEvent.click(screen.getByRole('combobox', { name: 'Cluster' }))
    await userEvent.click(screen.getByRole('option', { name: 'nuc-edge' }))
    await userEvent.click(screen.getByTestId('reach-fusion-server-cluster-save'))
    expect(setCluster).toHaveBeenCalledWith(expect.anything(), 'op-central', 'cl-1')
  })

  it('fills the list in by itself once the addresses are there, and asks again when the person comes back', async () => {
    candidates.mockResolvedValueOnce({ found: true, candidates: [], serverCluster: { state: 'noAgent', source: 'install', clusterId: 'cl-9' } })
    candidates.mockResolvedValue({ found: true, candidates: [np], serverCluster: { state: 'known', source: 'install' } })
    open()
    expect(await screen.findByTestId('reach-fusion-server-cluster')).toBeTruthy()
    window.dispatchEvent(new Event('focus'))
    expect(await screen.findByTestId('reach-fusion-candidate')).toBeTruthy()
  })
})

describe('choosing the address', () => {
  const mesh = { id: 'node-service-port|100.64.0.172:4317', address: '100.64.0.172:4317', kind: 'node-service-port' as const, source: 'Node nuc.', node: 'nuc', network: 'mesh' as const }
  const pub = { id: 'node-service-port|147.102.13.113:4317', address: '147.102.13.113:4317', kind: 'node-service-port' as const, source: 'Node nuc.', node: 'nuc', network: 'public' as const }
  const two: AddressCandidates = { found: true, hostClusterId: 'c-nuc', hostClusterName: 'nuc', candidates: [mesh, pub], serverCluster: { state: 'known', source: 'install', clusterId: 'c-nuc' } }
  const agent = (id: string, clusterId: string, measure: { configured: boolean; enabled: boolean } | null) => {
    topology.agents.push({ id, name: id, clusterId, status: 'approved', connected: true })
    rawAgents.push({ id, diagnostics: { collectors: measure ? [{ name: 'measure', producing: true, reporting: 0, expected: 0, ...measure }] : [] } })
  }

  it('chooses nothing among several addresses: it asks, and says how to choose', async () => {
    candidates.mockResolvedValue(two)
    open()
    await screen.findAllByTestId('reach-fusion-candidate')
    expect(screen.getAllByRole('radio').some((r) => (r as HTMLInputElement).checked)).toBe(false)
    expect(screen.getByTestId('reach-fusion-save')).toBeDisabled()
    expect(screen.getByTestId('reach-fusion-pick-note')).toHaveTextContent('a mesh address if they are all on that mesh, a public one otherwise')
    // No other cluster: nothing to test from, and nothing said about it.
    expect(screen.queryByTestId('reach-fusion-test')).toBeNull()
    await userEvent.click(screen.getAllByRole('radio')[1])
    expect(screen.getByTestId('reach-fusion-save')).toBeEnabled()
    expect(screen.queryByTestId('reach-fusion-pick-note')).toBeNull()
  })

  it('keeps the address recorded, and takes the only one found', async () => {
    candidates.mockResolvedValue(two)
    const first = render(<MemoryRouter><ReachFusionWizard operator={{ ...op, address: '147.102.13.113:4317' }} central={centralDoc({ exposed: true })} onClose={() => {}} onDone={() => {}} /></MemoryRouter>)
    await screen.findAllByTestId('reach-fusion-candidate')
    expect((screen.getAllByRole('radio')[1] as HTMLInputElement).checked).toBe(true)
    first.unmount()
    candidates.mockResolvedValue({ ...two, candidates: [pub] })
    open()
    await screen.findByTestId('reach-fusion-candidate')
    expect((screen.getAllByRole('radio')[0] as HTMLInputElement).checked).toBe(true)
  })

  it('tests the addresses from another cluster, and chooses the only one that answered from there', async () => {
    candidates.mockResolvedValue(two)
    topology.clusters = [{ id: 'c-nuc', name: 'nuc' }, { id: 'c-sun', name: 'sunrise' }, { id: 'c-edge', name: 'edge' }]
    agent('a-nuc', 'c-nuc', { configured: true, enabled: true }) // the server's own cluster: not a place to test from
    agent('a-sun', 'c-sun', { configured: true, enabled: true })
    agent('a-edge', 'c-edge', null) // connection timing not installed
    readTests.mockResolvedValue({ tests: [
      { id: '1', address: '100.64.0.172:4317', state: 'unreachable', samples: 3, failed: 3, created: '2026-12-07T10:00:01Z' },
      { id: '2', address: '147.102.13.113:4317', state: 'reachable', samples: 3, failed: 0, rttP50Ms: 12, created: '2026-12-07T10:00:01Z' },
    ] })
    open()
    const bar = await screen.findByTestId('reach-fusion-test')
    expect(bar).toHaveTextContent('Test from')
    expect(bar).toHaveTextContent('Connection timing is off in edge')
    expect(screen.getByRole('combobox', { name: 'Test from' })).toHaveTextContent('sunrise')
    await userEvent.click(screen.getByTestId('reach-fusion-test-start'))
    expect(startTests).toHaveBeenCalledWith(expect.anything(), 'a-sun', ['100.64.0.172:4317', '147.102.13.113:4317'])
    await waitFor(() => expect(screen.getAllByTestId('reach-fusion-result').map((r) => r.getAttribute('data-state'))).toEqual(['unreachable', 'reachable']), { timeout: 5000 })
    expect(screen.getAllByTestId('reach-fusion-result')[1]).toHaveTextContent('Reachable from sunrise (12 ms)')
    // The one that answered from sunrise is chosen; the person can still choose the other.
    expect((screen.getAllByRole('radio')[1] as HTMLInputElement).checked).toBe(true)
    await userEvent.click(screen.getByTestId('reach-fusion-save'))
    expect(setAddress).toHaveBeenCalledWith(expect.anything(), 'op-central', '147.102.13.113:4317')
  })

  it('tests the address recorded when it is not among those found, and says what it is doing', async () => {
    candidates.mockResolvedValue({ found: true, candidates: [{ id: 'recorded|147.102.13.113:4317', address: '147.102.13.113:4317', kind: 'recorded', source: 'Recorded.', recorded: true }] })
    topology.clusters = [{ id: 'c-sun', name: 'sunrise' }]
    agent('a-sun', 'c-sun', { configured: true, enabled: true })
    render(<MemoryRouter><ReachFusionWizard operator={{ ...op, address: '147.102.13.113:4317' }} central={centralDoc({ exposed: true })} onClose={() => {}} onDone={() => {}} /></MemoryRouter>)
    const start = await screen.findByTestId('reach-fusion-test-start')
    expect(start).toBeEnabled()
    await userEvent.click(start)
    expect(startTests).toHaveBeenCalledWith(expect.anything(), 'a-sun', ['147.102.13.113:4317'])
    expect(await screen.findByTestId('reach-fusion-test-status')).toHaveTextContent('sunrise is trying the address')
    expect(screen.getByTestId('reach-fusion-other-result')).toHaveTextContent('Testing from sunrise')
  })

  it('names the reason when a test cannot be started', async () => {
    candidates.mockResolvedValue(two)
    topology.clusters = [{ id: 'c-sun', name: 'sunrise' }]
    agent('a-sun', 'c-sun', { configured: true, enabled: true })
    const { ApiError } = await import('@/lib/api')
    startTests.mockRejectedValueOnce(new ApiError(409, 'this agent is not connected right now, so it cannot test anything. Try again once it is back'))
    open()
    await userEvent.click(await screen.findByTestId('reach-fusion-test-start'))
    expect(await screen.findByTestId('reach-fusion-test-error')).toHaveTextContent('not connected right now')
  })

  it('says how to test when no other cluster can', async () => {
    candidates.mockResolvedValue(two)
    topology.clusters = [{ id: 'c-sun', name: 'sunrise' }]
    agent('a-sun', 'c-sun', { configured: true, enabled: false })
    open()
    const bar = await screen.findByTestId('reach-fusion-test')
    expect(bar).toHaveTextContent('Connection timing is off in sunrise')
    expect(screen.queryByTestId('reach-fusion-test-start')).toBeNull()
  })
})

describe('initialAddress', () => {
  it('is the recorded one, else the only one found, else the only one reached, else nothing', async () => {
    const { initialAddress } = await import('@/features/pipeline/lib/reachFusion')
    const c = (address: string) => ({ id: address, address, kind: 'node-port' as const, source: '' })
    expect(initialAddress('9.9.9.9:4317', [c('a:1'), c('b:1')], () => false)).toBe('9.9.9.9:4317')
    expect(initialAddress(undefined, [c('a:1')], () => false)).toBe('a:1')
    expect(initialAddress(undefined, [c('a:1'), c('b:1')], () => false)).toBe('')
    expect(initialAddress(undefined, [c('a:1'), c('b:1')], (x) => x === 'b:1')).toBe('b:1')
    expect(initialAddress(undefined, [c('a:1'), c('b:1')], () => true)).toBe('')
  })
})
