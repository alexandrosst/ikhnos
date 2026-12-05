import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, test, vi } from 'vitest'
import { create } from 'zustand'
import { useEffectiveModel } from '@/store/effectiveModel'
import { useObserved } from '@/store/observed'

// The model is asked for conditionally: the tag of the answer held goes with the request and the server says 304 while it has not changed.
// That is only right while an answer is held. Once it was dropped (sign-out, a switch of organisation and back) a 304 would leave nothing.

type S = { polledAt?: number; state?: { generatedAt: string }; conn: () => { url: string; org: string } | null }
const server = vi.hoisted(() => ({ store: undefined as unknown as { getState: () => S; setState: (p: Partial<S>) => void } & ((sel: (s: S) => unknown) => unknown) }))
vi.mock('@/store/server', () => {
  const store = create<S>(() => ({ polledAt: 1, state: { generatedAt: new Date().toISOString() }, conn: () => ({ url: '', org: 'o' }) }))
  server.store = store as never
  return { useServer: store }
})

const MODEL = { entities: [] }
const modelIfChanged = vi.fn(async (_c: unknown, etag: string | undefined) => (etag === 'e1' ? undefined : { model: MODEL, etag: 'e1' }))
vi.mock('@/lib/api', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/lib/api')>()
  return { ...real, api: { ...real.api, modelIfChanged: (c: unknown, etag: string | undefined) => modelIfChanged(c, etag) } }
})

describe('the effective model after it was cleared', () => {
  test('is read again in full, instead of being asked whether the dropped copy is still current', async () => {
    const { result } = renderHook(() => useEffectiveModel())
    await waitFor(() => expect(result.current).toBe(MODEL))
    expect(modelIfChanged).toHaveBeenLastCalledWith(expect.anything(), undefined)

    // A tick where nothing changed: asked with the tag, answered 304, the model held stays.
    act(() => server.store.setState({ polledAt: 2 }))
    await waitFor(() => expect(modelIfChanged).toHaveBeenCalledTimes(2))
    expect(modelIfChanged).toHaveBeenLastCalledWith(expect.anything(), 'e1')
    expect(result.current).toBe(MODEL)

    // Signed out and in again: what was observed is cleared, and the next tick must bring the model back.
    act(() => useObserved.getState().clear())
    expect(result.current).toBeUndefined()
    act(() => server.store.setState({ polledAt: 3 }))
    await waitFor(() => expect(modelIfChanged).toHaveBeenCalledTimes(3))
    expect(modelIfChanged).toHaveBeenLastCalledWith(expect.anything(), undefined)
    await waitFor(() => expect(result.current).toBe(MODEL))
  })
})
