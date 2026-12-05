import { History, UserRound } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { ICON_SM, LinkButton, SectionLabel, SkeletonLines } from '@/components/ui/primitives'
import { api, type Timeline } from '@/lib/api'
import { kindLabel } from '@/lib/history'
import { useLoad } from '@/lib/useLoad'
import { useConn, useServer } from '@/store/server'

const when = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const show = (v: unknown) => {
  if (v === undefined || v === null || v === '') return '—'
  const s = typeof v === 'string' ? v : JSON.stringify(v)
  return s.length > 60 ? `${s.slice(0, 57)}…` : s
}

/** The kinds of record the graph keeps a history for. */
export const HISTORY_KINDS = new Set(['cluster', 'node', 'service', 'external', 'agent', 'application'])

/**
 * One record's life, from the graph: every state it was in, what changed between them, the events about it,
 * and what people did to it. Loaded only when asked for, and only offered when the server keeps a graph.
 */
export default function EntityHistory({ kind, id }: { kind: string; id: string }) {
  const conn = useConn()
  const status = useServer((s) => s.status)
  const [tl, setTl] = useState<Timeline | null>(null)
  const [state, setState] = useState<'idle' | 'loading' | 'none' | 'error'>('idle')
  // Each read takes a number and only the newest may write its answer, so a slow read about one record (or one organisation) that comes back
  // after the panel moved on cannot put that record's timeline under the one now shown.
  const newest = useRef(0)
  const org = useServer((s) => s.orgId)
  const subject = `${org ?? ''}|${kind}|${id}`
  const [shown, setShown] = useState(subject)
  if (shown !== subject) {
    // Adjusting state while rendering, the documented way to follow a prop: a timeline belongs to the record it was read for, so another
    // record starts again from the button instead of showing the last one's history under its name.
    setShown(subject)
    setTl(null)
    setState('idle')
  }
  // A read still out for the record left behind is no longer the newest, so it is dropped when it comes back.
  useEffect(() => {
    newest.current++
  }, [subject])

  // Offered only when the server keeps a graph (and it is ready); a failed read means not offered.
  const storage = useLoad((c) => api.storage(c), { enabled: status === 'connected', failure: 'Could not read where history is kept.' }).data
  const enabled = storage?.backend === 'neo4j' && !!storage.ready
  if (!enabled || !HISTORY_KINDS.has(kind)) return null

  const load = async () => {
    const mine = ++newest.current
    setState('loading')
    try {
      const next = await api.timeline(conn, kind, id)
      if (mine !== newest.current) return
      setTl(next)
      setState('idle')
    } catch (e) {
      if (mine !== newest.current) return
      setState((e as { status?: number }).status === 404 ? 'none' : 'error')
    }
  }

  return (
    <div className="border-t border-nb-850 px-5 py-4" data-testid="entity-history">
      <SectionLabel className="mb-2">History</SectionLabel>
      {!tl && state === 'idle' && (
        <LinkButton onClick={() => void load()} className="flex items-center gap-2 text-sm" data-testid="entity-history-load">
          <History size={ICON_SM} aria-hidden /> Show how this changed over time
        </LinkButton>
      )}
      {state === 'loading' && <SkeletonLines lines={3} className="max-w-sm" />}
      {state === 'none' && <p className="text-sm text-nb-500">Nothing has been recorded for this yet. It appears after the next recording.</p>}
      {state === 'error' && <p className="text-sm text-bad" role="alert">The history could not be read.</p>}
      {tl && (
        <div className="space-y-4">
          <ol className="space-y-3" data-testid="entity-versions">
            {tl.versions.map((v, i) => (
              <li key={v.from} className="border-l border-nb-800 pl-3">
                <div className="text-xs text-nb-500">
                  {when(v.from)} {v.to ? `→ ${when(v.to)}` : <span className="text-ok">→ now</span>}
                </div>
                <div className="text-sm text-nb-300">
                  {i === tl.versions.length - 1 ? 'First recorded' : 'Changed'}
                  {v.status ? <span className="ml-2 text-xs text-nb-500">{v.status}</span> : null}
                </div>
                {v.explains && v.explains.length > 0 && (
                  <ul className="mt-1 space-y-0.5 text-xs text-nb-500" data-testid="entity-version-explains">
                    {v.explains.map((ex) => (
                      <li key={ex.id}>
                        because {kindLabel(ex.kind)}{ex.detail ? `: ${ex.detail}` : ''}
                        {ex.cause && <span className="italic"> (likely {ex.cause})</span>}
                      </li>
                    ))}
                  </ul>
                )}
                {v.changes.length > 0 && (
                  <ul className="mt-1 space-y-0.5 text-xs text-nb-400">
                    {v.changes.map((c) => (
                      <li key={c.field} className="break-words">
                        <span className="text-nb-300">{c.field}</span>: {show(c.from)} <span className="text-nb-600">→</span> {show(c.to)}
                      </li>
                    ))}
                  </ul>
                )}
              </li>
            ))}
          </ol>
          {tl.events.length > 0 && (
            <div>
              <div className="mb-1 text-xs text-nb-500">What ikhnos noticed</div>
              <ul className="space-y-1 text-xs text-nb-400">
                {tl.events.map((e) => (
                  <li key={e.id}>
                    <span className="text-nb-500">{when(e.at)}</span> · {kindLabel(e.kind)}{e.detail ? `: ${e.detail}` : ''}
                    {e.cause && <span className="italic text-nb-500"> (likely {e.cause})</span>}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {tl.audit.length > 0 && (
            <div>
              <div className="mb-1 text-xs text-nb-500">What people did</div>
              <ul className="space-y-1 text-xs text-nb-400" data-testid="entity-audit">
                {tl.audit.map((a) => (
                  <li key={a.id} className="flex items-baseline gap-1.5">
                    <UserRound size={ICON_SM} className="shrink-0 translate-y-0.5 text-nb-500" aria-hidden />
                    <span><span className="text-nb-300">{a.actor}</span> {a.action}{a.detail ? ` — ${a.detail}` : ''} <span className="text-nb-500">{when(a.at)}</span></span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
