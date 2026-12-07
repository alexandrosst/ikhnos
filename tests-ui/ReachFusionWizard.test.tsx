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
vi.mock('@/store/server', () => ({
  useServer: (selector?: (s: { conn: typeof connFn }) => unknown) => {
    const state = { conn: connFn }
    return selector ? selector(state) : state
  },
}))
vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return { ...actual, api: { ...actual.api, operatorAddressCandidates: (...a: unknown[]) => candidates(...a), setServerCluster: (...a: unknown[]) => setCluster(...a), setFusionExposure: (...a: unknown[]) => setExposure(...a) } }
})

const op = { id: 'op-central', name: 'Central (FUSION)' } as RegionalOperator
type Central = NonNullable<FusionStatus['central']>
const centralDoc = (over: Partial<Central> = {}): Central => ({ operatorId: 'op-central', endpoint: 'ikhnos-fusion-central.ikhnos.svc:4317', exposed: false, exists: true, service: 'ikhnos-fusion-central', namespace: 'ikhnos', canExpose: true, serviceType: 'NodePort', ...over })
const open = (central: Central = centralDoc()) => render(<MemoryRouter><ReachFusionWizard operator={op} central={central} onClose={() => {}} onDone={() => {}} /></MemoryRouter>)
const lb = { id: 'load-balancer|203.0.113.9:4317', address: '203.0.113.9:4317', kind: 'load-balancer' as const, source: 'The address the load balancer gave the Service.' }
const np = { id: 'node-port|10.20.0.14:31317', address: '10.20.0.14:31317', kind: 'node-port' as const, source: 'Node n1.', node: 'n1' }

beforeEach(() => {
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
