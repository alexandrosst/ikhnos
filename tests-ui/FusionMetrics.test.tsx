import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, test, vi } from 'vitest'
import type { FusionMetricCatalogue } from '@/lib/api'
import { FusionMetrics } from '@/features/fusion/components/FusionMetrics'

const doc: FusionMetricCatalogue = {
  from: '2026-12-06T00:00:00Z', to: '2026-12-07T00:00:00Z', limit: 2000, truncated: false,
  families: [
    { id: 'host-memory', label: 'Host memory', category: 'system', description: 'Memory of each node by state.', source: 'The host collector (hostmetrics), on every node.', enable: 'Resource usage, in the telemetry settings.', arriving: 1,
      metrics: [{ name: 'system_memory_usage_bytes', otel: 'system.memory.usage', type: 'gauge', unit: 'By', description: 'Bytes of memory in use.', known: true, arriving: true }] },
    { id: 'energy', label: 'Energy', category: 'system', description: 'Power and energy drawn.', enable: 'Energy, in the telemetry settings.', arriving: 0, metrics: [] },
    { id: 'k8s-pods', label: 'Pods', category: 'kubernetes', description: 'Each pod.', arriving: 0,
      metrics: [{ name: 'k8s_pod_network_io_bytes_total', type: 'counter', unit: 'By', description: 'Network bytes received and sent.', known: true, arriving: false }] },
    { id: 'application', label: 'Applications’ own metrics', category: 'application', description: 'What your applications report.', arriving: 1,
      metrics: [{ name: 'shop_orders_total', known: false, arriving: true }] },
  ],
}

vi.mock('@/store/server', () => ({ useServer: (sel?: (s: unknown) => unknown) => { const s = { conn: () => ({ url: '', org: 'o' }) }; return sel ? sel(s) : s } }))
vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return { ...actual, api: { ...actual.api, getFusionMetricCatalogue: async () => doc } }
})

describe('FusionMetrics', () => {
  test('lists the families by category, says what turns one on, and opens an arriving metric in Prometheus', async () => {
    const user = userEvent.setup()
    const open = vi.fn()
    render(<FusionMetrics onOpenMetric={open} />)
    const system = await screen.findByTestId('catalogue-system')
    expect(within(system).getByTestId('catalogue-family-energy')).toHaveTextContent('not arriving')
    await user.click(within(screen.getByTestId('catalogue-family-energy')).getByText('Energy'))
    expect(screen.getByTestId('catalogue-family-energy')).toHaveTextContent('Turned on by: Energy, in the telemetry settings.')
    expect(screen.getByTestId('catalogue-kubernetes')).toBeInTheDocument()
    expect(screen.getByTestId('catalogue-count')).toHaveTextContent('2 metrics arrived in the last 24 hours')

    await user.click(within(screen.getByTestId('catalogue-family-host-memory')).getByText('Host memory'))
    const row = screen.getByTestId('catalogue-metric-system_memory_usage_bytes')
    expect(row).toHaveTextContent('gauge · bytes')
    expect(row).toHaveTextContent('Bytes of memory in use.')
    await user.click(screen.getByTestId('catalogue-open-system_memory_usage_bytes'))
    expect(open).toHaveBeenCalledWith('system_memory_usage_bytes')
  })

  test('searching opens the families that match; only what arrives hides the rest', async () => {
    const user = userEvent.setup()
    render(<FusionMetrics onOpenMetric={() => undefined} />)
    await user.type(await screen.findByTestId('catalogue-search'), 'network')
    expect(screen.getByTestId('catalogue-metric-k8s_pod_network_io_bytes_total')).toBeVisible()
    expect(screen.queryByTestId('catalogue-family-host-memory')).toBeNull()
    expect(screen.queryByTestId('catalogue-open-k8s_pod_network_io_bytes_total')).toBeNull() // not arriving: nothing to graph
    await user.clear(screen.getByTestId('catalogue-search'))
    await user.click(screen.getByTestId('catalogue-arriving'))
    expect(screen.queryByTestId('catalogue-family-energy')).toBeNull()
    expect(screen.queryByTestId('catalogue-family-k8s-pods')).toBeNull()
    expect(screen.getByTestId('catalogue-family-application')).toBeInTheDocument()
  })
})
