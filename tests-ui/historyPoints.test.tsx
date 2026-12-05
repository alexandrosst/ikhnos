import { act } from '@testing-library/react'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import type { HistoryPoint } from '@/lib/history'
import { useHistoryView } from '@/store/history'

// The recorded moments the banner steps through belong to one organisation: going back to now (which a switch of organisation and a
// sign-out also do) must not leave the last organisation's list to be stepped through in the next one.

const history = vi.fn<(c: unknown) => Promise<{ points: HistoryPoint[] }>>()
vi.mock('@/lib/api', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/lib/api')>()
  return { ...real, api: { ...real.api, history: (c: unknown) => history(c) } }
})

const pts = (...at: string[]) => at.map((a) => ({ at: a })) as HistoryPoint[]

beforeEach(() => {
  history.mockReset()
  act(() => useHistoryView.getState().live())
})

describe('the list of recorded moments', () => {
  test('is dropped by going back to now, so the banner reads it again for the organisation then in use', async () => {
    history.mockResolvedValue({ points: pts('2026-01-01T00:00:00Z') })
    await act(() => useHistoryView.getState().loadPoints({ url: '', org: 'a' }))
    expect(useHistoryView.getState().points).toHaveLength(1)
    act(() => useHistoryView.getState().live())
    expect(useHistoryView.getState().points).toEqual([])
  })

  test('read for an organisation that was left while it was being read is not kept', async () => {
    let finish!: (v: { points: HistoryPoint[] }) => void
    history.mockImplementation(() => new Promise((r) => (finish = r)))
    const loading = useHistoryView.getState().loadPoints({ url: '', org: 'a' })
    act(() => useHistoryView.getState().live())
    await act(async () => {
      finish({ points: pts('2026-01-01T00:00:00Z') })
      await loading
    })
    expect(useHistoryView.getState().points).toEqual([])
  })
})
