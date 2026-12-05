import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import AgentsPage from '@/features/agents/AgentsPage'
import EntityHistory from '@/features/history/components/EntityHistory'
import type { Timeline } from '@/lib/api'
import type { Agent, Cluster } from '@/lib/types'

// What one agent's detail holds in its own state (the access level being edited, the timeline read for it) belongs to that agent alone:
// opening another one must start again, not carry the draft over so that Save writes it to the wrong agent.

const cl = (over: Partial<Cluster> = {}) => ({ id: 'c1', name: 'edge-1', tier: 'edge', source: 'discovered', state: 'live', orgId: 'o', ...over }) as Cluster
const ag = (over: Partial<Agent> = {}) => ({ id: 'a1', clusterId: 'c1', status: 'approved', accessTier: 2, installedTier: 2, name: 'edge-1', version: '1.0.0', modules: [], fingerprint: 'x', connected: true, ...over }) as Agent
const diagnostics = { reportedAt: new Date().toISOString(), agentVersion: '1', uptimeSeconds: 1, installedTier: 2, approvedTier: 2, effectiveTier: 2, pausedCollectors: [], excludedNamespaces: 0, collectors: [], informers: [], problems: [], installedTelemetry: [], scope: { description: '', namespaces: 5, inScope: 5 } }

const agents = [ag({ id: 'a', name: 'alpha', clusterId: 'c1' }), ag({ id: 'b', name: 'bravo', clusterId: 'c2' })]
const topologyState = { agents, clusters: [cl({ id: 'c1', name: 'edge-1' }), cl({ id: 'c2', name: 'edge-2' })], sites: [], suggestions: [], nodes: [] }
let orgId = 'o'
const serverState = {
  status: 'connected',
  canEdit: () => true,
  info: { implementedTier: 2 },
  state: { agents: agents.map((a) => ({ ...a, diagnostics })) },
  conn: () => ({ url: '', org: orgId }),
  refresh: async () => undefined,
  boostPolling: async () => undefined,
  reloadInfo: async () => undefined,
}

const setAgentTier = vi.fn(async (..._a: unknown[]) => undefined)
const timeline = vi.fn<(c: unknown, kind: string, id: string) => Promise<Timeline>>()
vi.mock('@/lib/api', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...real,
    api: {
      ...real.api,
      setAgentTier: (...a: unknown[]) => setAgentTier(...a),
      setAgentConsent: async () => undefined,
      storage: async () => ({ backend: 'neo4j', ready: true }),
      timeline: (c: unknown, kind: string, id: string) => timeline(c, kind, id),
    },
  }
})
vi.mock('@/store/topology', () => ({ useTopology: () => topologyState }))
vi.mock('@/store/server', () => ({
  useServer: (selector?: (s: typeof serverState & { orgId: string }) => unknown) => {
    const s = { ...serverState, orgId }
    return selector ? selector(s) : s
  },
  useConn: () => ({ url: '', org: orgId }),
}))
vi.mock('@/features/discovery/components/ConnectFlow', () => ({
  useConnectFlow: () => ({ start: vi.fn(), dialogs: null, canStart: false, wizardOpen: false }),
}))

const tl = (status: string): Timeline => ({ versions: [{ from: '2026-01-01T00:00:00Z', status, changes: [] }], events: [], audit: [] }) as unknown as Timeline

beforeEach(() => {
  setAgentTier.mockClear()
  timeline.mockReset()
  orgId = 'o'
})

describe('switching the open agent', () => {
  test('in the map, a level chosen for one agent is not saved to the next one opened', async () => {
    render(
      <MemoryRouter initialEntries={['/agents?view=map']}>
        <AgentsPage />
      </MemoryRouter>,
    )
    const node = (name: string) => screen.getAllByTestId('agent-node').find((n) => n.textContent?.includes(name))!
    fireEvent.click(node('alpha'))
    fireEvent.click(await screen.findByTestId('tier-option-1'))
    expect(screen.getByTestId('consent-save')).toBeEnabled()

    fireEvent.click(node('bravo'))
    expect(screen.getByTestId('agent-detail')).toHaveTextContent('bravo')
    // Bravo has been edited by no one: nothing to save, and saving anyway must not carry alpha's level to it.
    expect(screen.getByTestId('consent-save')).toBeDisabled()
    fireEvent.click(screen.getByTestId('consent-save'))
    await act(async () => {})
    expect(setAgentTier).not.toHaveBeenCalled()
  })

  test('a record\'s history is not shown under another record, even when its slow read comes back last', async () => {
    let finishA!: (t: Timeline) => void
    timeline.mockImplementation((_c, _k, id) => (id === 'a' ? new Promise<Timeline>((r) => (finishA = r)) : Promise.resolve(tl('state-of-b'))))
    const { rerender } = render(<EntityHistory kind="agent" id="a" />)
    fireEvent.click(await screen.findByTestId('entity-history-load'))
    rerender(<EntityHistory kind="agent" id="b" />)
    fireEvent.click(await screen.findByTestId('entity-history-load'))
    await waitFor(() => expect(screen.getByTestId('entity-versions')).toHaveTextContent('state-of-b'))
    await act(async () => finishA(tl('state-of-a')))
    expect(screen.getByTestId('entity-versions')).toHaveTextContent('state-of-b')
    expect(screen.getByTestId('entity-versions')).not.toHaveTextContent('state-of-a')
  })

  test('a timeline read for one record is dropped when another record is shown', async () => {
    timeline.mockResolvedValue(tl('state-of-a'))
    const { rerender } = render(<EntityHistory kind="agent" id="a" />)
    fireEvent.click(await screen.findByTestId('entity-history-load'))
    await screen.findByTestId('entity-versions')
    rerender(<EntityHistory kind="agent" id="b" />)
    expect(screen.queryByTestId('entity-versions')).toBeNull()
    expect(screen.getByTestId('entity-history-load')).toBeInTheDocument()
  })
})
