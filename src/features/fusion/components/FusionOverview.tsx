import { CircleCheck, ExternalLink } from 'lucide-react'
import { useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { type useFusion } from '@/features/fusion/components/useFusion'
import { FusionSection, ROWS } from '@/features/fusion/components/FusionSection'
import { StatusChip } from '@/features/fusion/components/StatusChip'
import { DiskBar, FillsIn } from '@/features/fusion/components/StoreBars'
import { buttonClass } from '@/components/ui/buttonClass'
import { AttentionList } from '@/components/ui/AttentionList'
import { Button, Callout, Card, CopyButton, ICON_MD, ICON_SM, SectionLabel, Waiting } from '@/components/ui/primitives'
import { type FusionComponent, type FusionRetention } from '@/lib/api'
import { DASHBOARD_GROUPS, DASHBOARDS } from '@/features/fusion/lib/dashboards'
import { FusionPicture } from '@/features/fusion/components/FusionPicture'
import { fusionPicture, type SendingHop } from '@/features/fusion/lib/fusionPicture'
import { fusionSentence, type FusionProblem, partHealth } from '@/features/fusion/lib/fusionStatus'
import { useServer } from '@/store/server'

const PART_NOTE: Record<FusionComponent['component'], string> = {
  central: 'the way in',
  metrics: 'metrics',
  logs: 'logs',
  traces: 'traces',
  grafana: 'dashboards',
}

/** The one thing to do about a problem, as the kind of control it is. */
function Action({ problem, onRefresh }: { problem: FusionProblem; onRefresh: () => void }) {
  const a = problem.action
  if (a.kind === 'link') return <Link className={buttonClass('secondary', 'sm')} to={a.to}>{a.label}</Link>
  if (a.kind === 'copy') return <CopyButton text={a.text} label={a.label} />
  return <Button size="sm" onClick={onRefresh}>{a.label}</Button>
}

/** Where the Pipeline page opens the central operator's wizard that lets other clusters send to FUSION. */
export const REACH_FUSION_PATH = '/pipeline?reach=fusion'

const REACH_HINT_KEY = 'ikhnos-fusion-reach-hint/dismissed'

/** Whether the hint was put away in this browser, for this organisation. Blocked storage reads as "not put away". */
function hintDismissed(org: string | undefined): boolean {
  try {
    return !!org && localStorage.getItem(`${REACH_HINT_KEY}/${org}`) === '1'
  } catch {
    return false
  }
}

/** On top of the overview while only this cluster can send to FUSION: a cluster on its own needs nothing more, so it is a hint and not a
 *  problem, and "Not now" puts it away (the line under the parts keeps the same way there). */
function ReachHint({ central }: { central: NonNullable<ReturnType<typeof useFusion>['status']>['central'] }) {
  const navigate = useNavigate()
  const org = useServer((s) => s.conn)()?.org
  const [hidden, setHidden] = useState(() => hintDismissed(org))
  if (!central || !central.exists || central.exposed || hidden) return null
  const open = central.serviceType === 'NodePort' || central.serviceType === 'LoadBalancer'
  const dismiss = () => {
    setHidden(true)
    try {
      if (org) localStorage.setItem(`${REACH_HINT_KEY}/${org}`, '1')
    } catch {
      /* storage unavailable: the hint comes back next visit */
    }
  }
  return (
    <Callout tone="info" size="lg" className="mb-6" title={open ? 'FUSION is open to other clusters, but has no address yet' : 'Only this cluster can send to FUSION'} data-testid="fusion-reach-hint">
      <p className="text-nb-400">
        {open
          ? `Its central operator is open as a ${central.serviceType === 'NodePort' ? 'node port' : 'load balancer'}. Pick the address other clusters dial, and their install commands use it.`
          : 'Clusters elsewhere send through FUSION’s central operator, which listens inside this cluster only. Open it on a node port or a load balancer, then pick the address they dial.'}
      </p>
      <div className="mt-3 flex flex-wrap gap-2">
        <Button variant="primary" size="sm" onClick={() => navigate(REACH_FUSION_PATH)} data-testid="fusion-reach-hint-open">{open ? 'Pick the address' : 'Let other clusters send'}</Button>
        <Button size="sm" variant="ghost" onClick={dismiss} data-testid="fusion-reach-hint-dismiss">Not now</Button>
      </div>
    </Callout>
  )
}

/** What needs attention first, then what FUSION is made of. Problems are derived from what the server reports (see fusionProblems); each one
 *  says what is wrong in a sentence and has one thing to do about it. */
export function FusionOverview({ fusion, problems, retention, hops, now, onOpenDashboard }: { fusion: ReturnType<typeof useFusion>; /** Who sends in, from the Pipeline page's counts. */ hops: SendingHop[]; problems: FusionProblem[]; retention: FusionRetention | null; now: number; /** Opens one of the shipped Grafana dashboards, by uid, in a new tab. */ onOpenDashboard?: (uid: string) => void }) {
  const status = fusion.status!
  const sentence = fusionSentence(status, now)
  const parts = status.components ?? []
  const picture = useMemo(() => fusionPicture({ status, retention, problems, hops, now }), [status, retention, problems, hops, now])
  const store = (c: FusionComponent) => retention?.available ? retention.stores.find((s) => s.component === c.component) : undefined
  return (
    <>
      <ReachHint central={status.central} />
      <FusionSection title="What needs attention" testId="fusion-attention">
        {sentence.kind === 'starting' ? (
          <Card className="px-5 py-4 text-sm text-nb-400" data-testid="fusion-status">
            {/* The one spinner of the page: the parts below show a still glyph. */}
            <Waiting testId="fusion-waiting"><span>{sentence.text}</span></Waiting>
            <p className="mt-1 text-xs text-nb-500">Usually under two minutes. You can leave this page.</p>
          </Card>
        ) : problems.length === 0 ? (
          <Card className="flex items-center gap-2 px-5 py-4 text-sm text-nb-400" data-testid="fusion-fine">
            <CircleCheck size={ICON_MD} className="shrink-0 text-ok" aria-hidden /> Nothing needs your attention.
          </Card>
        ) : (
          <AttentionList
            variant="cards"
            items={problems.map((p) => ({
              id: p.id,
              chip: <StatusChip status={p.health} />,
              title: p.title,
              detail: p.detail,
              action: <Action problem={p} onRefresh={() => void fusion.refresh()} />,
              tint: p.health === 'down' ? 'bad' : 'warn',
              testId: `fusion-problem-${p.id}`,
              attrs: { 'data-health': p.health },
            }))}
          />
        )}
      </FusionSection>

      {picture && (
        <FusionSection title="How data goes through FUSION" testId="fusion-flow">
          <FusionPicture model={picture} />
        </FusionSection>
      )}

      {parts.length > 0 && (
        <FusionSection title="Stores and central operator" testId="fusion-stores">
          <ul className={ROWS} data-testid="fusion-parts">
            {parts.map((c) => {
              const s = store(c)
              return (
                <li key={c.component} className="flex flex-wrap items-center gap-x-3 gap-y-0.5 px-4 py-3">
                  <span className="flex-1 text-nb-300 sm:w-36 sm:flex-none">{c.label}</span>
                  <span className="order-3 w-full min-w-0 text-nb-500 sm:order-none sm:w-auto sm:flex-1">
                    {PART_NOTE[c.component]}
                    {c.reason && c.ready < c.desired && <span className="ml-2 text-nb-400" data-testid={`fusion-reason-${c.component}`}>{c.reason}</span>}
                    {c.warning && c.ready >= c.desired && <span className="mt-1 block text-warn" data-testid={`fusion-warning-${c.component}`}>{c.warning}</span>}
                  </span>
                  {s && <span className="order-3 flex w-full flex-wrap items-center gap-x-4 gap-y-1 sm:order-none sm:w-auto"><FillsIn s={s} /><DiskBar s={s} /></span>}
                  <span className="ml-auto sm:ml-0 sm:flex sm:w-32 sm:justify-end"><StatusChip status={partHealth(c, sentence.kind, problems)} data-testid={`fusion-part-${c.component}`} /></span>
                </li>
              )
            })}
          </ul>
          {status.central && (
            <p className="mt-3 max-w-3xl text-xs leading-relaxed text-nb-500" data-testid="fusion-exposure">
              {status.central.exposed ? (
                <>Reachable from other clusters at <code className="font-mono text-nb-400">{status.central.endpoint}</code>.</>
              ) : (
                <>The central operator is reachable inside this cluster only (<code className="font-mono text-nb-400">{status.central.endpoint}</code>), so a cluster elsewhere cannot send to it yet. <Link className="text-accent hover:underline" to={REACH_FUSION_PATH} data-testid="fusion-exposure-open">Let other clusters send</Link></>
              )}
            </p>
          )}
        </FusionSection>
      )}

      {onOpenDashboard && status.links?.grafana && (
        <FusionSection title="Dashboards" description="They come with FUSION and read what it holds. They open in Grafana through this server, with your sign-in." testId="fusion-dashboards">
          <div className="space-y-5">
            {DASHBOARD_GROUPS.map((g) => (
              <div key={g}>
                <SectionLabel as="h3" className="mb-2">{g}</SectionLabel>
                <ul className="grid gap-2 sm:grid-cols-2" data-testid={`fusion-dashboards-${g.toLowerCase()}`}>
                  {DASHBOARDS.filter((d) => d.group === g).map((d) => (
                    <li key={d.uid}>
                      <button
                        type="button"
                        onClick={() => onOpenDashboard(d.uid)}
                        className="group flex h-full w-full items-start justify-between gap-3 rounded-xl border border-nb-850 bg-nb-925 px-4 py-3 text-left transition-[border-color,transform] duration-[var(--dur-fast)] hover:-translate-y-px hover:border-nb-700 focus-visible:outline-2 focus-visible:outline-accent"
                        data-testid={`fusion-dashboard-${d.uid}`}
                      >
                        <span className="min-w-0">
                          <span className="block text-sm font-medium text-nb-300">{d.title}</span>
                          <span className="mt-0.5 block text-xs text-nb-500">{d.about}</span>
                        </span>
                        <ExternalLink size={ICON_SM} className="mt-0.5 shrink-0 text-nb-600 transition-colors group-hover:text-accent" aria-hidden />
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </FusionSection>
      )}
    </>
  )
}
