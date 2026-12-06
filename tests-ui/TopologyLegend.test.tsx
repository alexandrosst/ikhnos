import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'
import TopologyLegend from '@/features/topology/components/TopologyLegend'

const draw = () =>
  render(<TopologyLegend groupBy="cluster" mesh={false} traffic connectionsOnly={false} clusterLinks pods={false} />)

describe('TopologyLegend', () => {
  afterEach(() => vi.useRealTimers())

  test('opens while the pointer is over it and goes away on its own a moment after it leaves', () => {
    vi.useFakeTimers()
    draw()
    expect(screen.queryByTestId('legend')).toBeNull()
    const chip = screen.getByTestId('legend-toggle')
    fireEvent.mouseEnter(chip)
    expect(screen.getByTestId('legend')).toBeInTheDocument()
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    fireEvent.mouseLeave(chip)
    // Still there for a moment, so crossing to the panel does not close it.
    expect(screen.getByTestId('legend')).toBeInTheDocument()
    act(() => vi.advanceTimersByTime(300))
    expect(screen.queryByTestId('legend')).toBeNull()
  })

  test('opens from the keyboard and closes with Escape', () => {
    draw()
    const chip = screen.getByTestId('legend-toggle')
    fireEvent.focus(chip)
    expect(screen.getByTestId('legend')).toBeInTheDocument()
    fireEvent.keyDown(chip, { key: 'Escape' })
    expect(screen.queryByTestId('legend')).toBeNull()
  })

  test('says what loss colours mean, and not which tier a cluster is in (each cluster box already says it)', () => {
    draw()
    fireEvent.click(screen.getByTestId('legend-toggle'))
    const legend = screen.getByTestId('legend')
    expect(legend).toHaveTextContent('Some loss')
    expect(legend).toHaveTextContent('Heavy loss')
    expect(legend).toHaveTextContent('Measured link')
    expect(legend).not.toHaveTextContent('Clusters')
  })
})
