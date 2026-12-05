import { ChartLine, ExternalLink } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import EntityHealthCard from '@/features/health/components/EntityHealthCard'
import { buttonClass } from '@/components/ui/buttonClass'
import { Card, EmptyState, ErrorBanner, ICON_SM, PageHeader, SectionHeading, SkeletonBlock, SkeletonLines } from '@/components/ui/primitives'
import { OpenError, useOpenPage } from '@/features/fusion/components/OpenPages'
import { useFusion } from '@/features/fusion/components/useFusion'
import { api, type Conn } from '@/lib/api'
import { entityLabel, type SelfTelemetryEntity } from '@/lib/selfHealth'
import { useConn, useServer } from '@/store/server'

/**
 * System health has a dashboard of its own in Grafana now ("ikhnos self": the server, and every cluster's agent by name, with history and
 * the moments agents joined or left). This is the way there, and what is below it is the same figures as they are right now, for a server
 * with no FUSION to draw them.
 */
function InGrafana() {
  const admin = useServer((s) => s.isAdmin())
  const fusion = useFusion(admin)
  const page = useOpenPage()
  const up = !!fusion.status?.links?.grafana
  return (
    <Card as="section" className="mb-6 flex flex-wrap items-center justify-between gap-4 px-5 py-4" data-testid="health-in-grafana">
      <div className="flex min-w-0 items-start gap-3">
        <ChartLine size={18} className="mt-0.5 shrink-0 text-accent" aria-hidden />
        <div className="min-w-0">
          <h2 className="text-sm font-medium text-nb-300">History and comparison are in Grafana</h2>
          <p className="mt-0.5 max-w-2xl text-sm text-nb-500">
            {up
              ? 'The “ikhnos self” dashboard draws the server and every cluster’s agent over time, by cluster name, and marks the moments agents joined or left.'
              : admin
                ? 'The “ikhnos self” dashboard comes with FUSION. Turn FUSION on, and this page links to it.'
                : 'The “ikhnos self” dashboard comes with FUSION; an administrator can open it.'}
          </p>
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {admin && !up && <Link to="/fusion" className={buttonClass('secondary')}>Go to FUSION</Link>}
        {up && (
          <button type="button" className={buttonClass('primary')} disabled={page.opening} onClick={() => void page.open('grafana', { dashboard: 'ikhnos-self' })} data-testid="health-open-grafana">
            <ExternalLink size={ICON_SM} aria-hidden /> Open “ikhnos self”
          </button>
        )}
      </div>
      {page.error && <div className="w-full"><OpenError message={page.error} /></div>}
    </Card>
  )
}

// Diagnostic, not primary, data - a touch coarser than HistoryPage's own 15s poll (itself already coarser
// than the main topology poll's 2-5s - see Layout.tsx's useServerPolling) felt like the right convention
// to match here rather than inventing a third cadence from nothing.
const POLL_MS = 15_000

/**
 * What running ikhnos itself costs, broken out per entity (the server process, and every connected
 * agent/cluster) - see backend/internal/server/admin_telemetry.go's own doc comment for exactly what the
 * API behind this returns and why. Read-only and diagnostic: nothing here is editable, and polling stays
 * coarse on purpose (see POLL_MS above).
 */
export default function SystemHealthPage() {
  const status = useServer((s) => s.status)
  const conn = useConn()
  if (status !== 'connected') {
    return (
      <>
        <PageHeader title="System Health" description="What running ikhnos itself costs, in your own clusters." />
        <EmptyState
          title="System Health needs a server"
          description="Connect to a server to see what its own process, and every connected agent's, is actually costing - memory, goroutines, CPU, and (when the hardware exposes them) network and power share."
        />
      </>
    )
  }
  // Keyed by the organisation: what was read for the one left must not stay on screen, under the new one's name, until its first answer.
  return <Connected key={conn.org ?? ''} conn={conn} />
}

function entityOrder(a: SelfTelemetryEntity, b: SelfTelemetryEntity): number {
  if (a.kind !== b.kind) return a.kind === 'server' ? -1 : 1
  return entityLabel(a).localeCompare(entityLabel(b))
}

function Connected({ conn }: { conn: Conn }) {
  const [entities, setEntities] = useState<SelfTelemetryEntity[] | null>(null)
  const [error, setError] = useState<string>()
  // Only the newest read may write its answer, and none after the page is gone: a slow poll that left before a quicker one must not
  // land after it and bring back older figures.
  const newest = useRef(0)

  const load = useCallback(async () => {
    const mine = ++newest.current
    try {
      const rows = await api.selfTelemetry(conn)
      if (mine !== newest.current) return
      setEntities(rows)
      setError(undefined)
    } catch (e) {
      if (mine !== newest.current) return
      // The copy already held stays visible; the next poll tries again - the same convention
      // store/server.ts's own refresh() uses for a transient hiccup, rather than yanking a working
      // dashboard blank over one missed poll.
      setError(e instanceof Error ? e.message : 'Self-telemetry could not be read.')
    }
  }, [conn])

  useEffect(() => {
    const reads = newest
    void load()
    const id = setInterval(() => document.visibilityState === 'visible' && void load(), POLL_MS)
    return () => {
      clearInterval(id)
      reads.current++ // a read still out when the page goes (or the connection changes) is no longer the newest
    }
  }, [load])

  return (
    <>
      <PageHeader
        title="System health"
        description="What running ikhnos itself costs, in your own clusters: memory, goroutines and CPU of the server and each agent."
      />
      <InGrafana />
      {error && <ErrorBanner className="mb-4">{error}</ErrorBanner>}
      <SectionHeading className="mb-3">Right now</SectionHeading>
      {entities === null ? (
        <div className="flex flex-col gap-6" aria-busy>
          {[0, 1].map((i) => (
            <div key={i} className="rounded-2xl border border-nb-850 bg-nb-920 p-5">
              <SkeletonLines lines={1} className="mb-4 w-48" />
              <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
                {[0, 1, 2].map((j) => (
                  <SkeletonBlock key={j} className="h-40 w-full rounded-xl" />
                ))}
              </div>
            </div>
          ))}
        </div>
      ) : entities.length === 0 ? (
        <EmptyState
          title="Nothing sampled yet"
          description="This appears once the server or a connected agent reports at least one self-telemetry reading - normally within its first sample cycle."
        />
      ) : (
        <div className="flex flex-col gap-6">
          {[...entities].sort(entityOrder).map((e) => (
            <EntityHealthCard key={e.id} entity={e} />
          ))}
        </div>
      )}
    </>
  )
}
