import clsx from 'clsx'
import { ExternalLink, Search } from 'lucide-react'
import { useMemo, useState } from 'react'
import { DataBoundary } from '@/components/ui/DataBoundary'
import { FusionSection } from '@/features/fusion/components/FusionSection'
import { Checkbox, CopyIconButton, Disclosure, ErrorBanner, ICON_SM, Input, Pill, SkeletonBlock } from '@/components/ui/primitives'
import { shownFamilies, unitWords } from '@/features/fusion/lib/catalogue'
import { api, type FusionCatalogueFamily, type FusionMetricCatalogue } from '@/lib/api'
import { useLoad } from '@/lib/useLoad'

const CATEGORY: Record<string, { title: string; description: string }> = {
  system: { title: 'System', description: 'The machines and the telemetry pipeline: hosts, energy, accelerators, the links between clusters.' },
  kubernetes: { title: 'Kubernetes', description: 'The cluster’s own objects: nodes, pods, containers, volumes and workloads.' },
  application: { title: 'Application', description: 'What applications report about themselves.' },
}

/** Every metric FUSION knows its telemetry to send, by category and family, with what each is, what turns a family on, and which arrive
 *  (over the last day). Read from the data API's catalogue, the same an API token reads. */
export function FusionMetrics({ onOpenMetric }: { onOpenMetric: (name: string) => void }) {
  const load = useLoad((c) => api.getFusionMetricCatalogue(c), { failure: 'Could not read the catalogue of metrics.' })
  return <DataBoundary load={load} loading={<SkeletonBlock className="h-64 w-full" />}>{(doc) => <Catalogue doc={doc} onOpenMetric={onOpenMetric} />}</DataBoundary>
}

function Catalogue({ doc, onOpenMetric }: { doc: FusionMetricCatalogue; onOpenMetric: (name: string) => void }) {
  const [query, setQuery] = useState('')
  const [onlyArriving, setOnlyArriving] = useState(false)
  const shown = useMemo(() => shownFamilies(doc.families, query, onlyArriving), [doc.families, query, onlyArriving])
  const searching = query.trim() !== ''
  const arriving = doc.families.reduce((n, f) => n + f.arriving, 0)
  return (
    <>
      {(doc.warnings ?? []).map((w) => <ErrorBanner key={w} className="mb-4">{w}</ErrorBanner>)}
      <div className="mb-6 flex flex-wrap items-center gap-x-5 gap-y-3">
        <label className="relative block w-full max-w-sm">
          <Search size={ICON_SM} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-nb-500" aria-hidden />
          <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search metrics (memory, pod network, loss...)" className="pl-9" aria-label="Search metrics" data-testid="catalogue-search" />
        </label>
        <label className="flex items-center gap-2 text-sm text-nb-400">
          <Checkbox checked={onlyArriving} onChange={(e) => setOnlyArriving(e.target.checked)} data-testid="catalogue-arriving" /> Only what arrives
        </label>
        <span className="text-xs text-nb-500" data-testid="catalogue-count">
          {arriving} {arriving === 1 ? 'metric' : 'metrics'} arrived in the last 24 hours{doc.truncated ? ' (more than were read)' : ''}
        </span>
      </div>
      {(['system', 'kubernetes', 'application'] as const).map((cat) => {
        const fams = shown.filter((f) => f.category === cat)
        if (fams.length === 0) return null
        return (
          <FusionSection key={cat} title={CATEGORY[cat].title} description={CATEGORY[cat].description} testId={`catalogue-${cat}`}>
            <div className="space-y-2">
              {fams.map((f) => <Family key={f.id} f={f} open={searching} onOpenMetric={onOpenMetric} />)}
            </div>
          </FusionSection>
        )
      })}
      {shown.length === 0 && <p className="text-sm text-nb-500" data-testid="catalogue-none">No metric matches.</p>}
    </>
  )
}

function Family({ f, open, onOpenMetric }: { f: FusionCatalogueFamily; open: boolean; onOpenMetric: (name: string) => void }) {
  const total = f.metrics.length
  return (
    <Disclosure
      key={open ? 'open' : 'closed'}
      defaultOpen={open}
      flush
      testId={`catalogue-family-${f.id}`}
      title={
        <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
          <span>{f.label}</span>
          {f.arriving > 0 ? <Pill className="text-[11px] text-ok">{f.arriving} arriving</Pill> : <Pill className="text-[11px] text-nb-500">not arriving</Pill>}
          <span className="font-normal text-nb-500">{f.description}</span>
        </span>
      }
    >
      <div className="space-y-1 px-4 py-3 text-xs text-nb-500">
        {f.source && <p><span className="text-nb-400">Sent by:</span> {f.source}</p>}
        {f.enable && <p><span className="text-nb-400">Turned on by:</span> {f.enable}</p>}
        {total === 0 && <p>No metric of it has arrived.</p>}
      </div>
      {total > 0 && (
        <ul className="divide-y divide-nb-850 border-t border-nb-850 text-sm">
          {f.metrics.map((m) => (
            <li key={m.name} className="flex flex-wrap items-start gap-x-4 gap-y-1 px-4 py-2.5" data-testid={`catalogue-metric-${m.name}`}>
              <span className={clsx('mt-1.5 size-2 shrink-0 rounded-full', m.arriving ? 'bg-ok' : 'bg-nb-700')} title={m.arriving ? 'Arriving' : 'Not arriving'} aria-label={m.arriving ? 'Arriving' : 'Not arriving'} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                  <code className="break-all font-mono text-[13px] text-nb-200">{m.name}</code>
                  {(m.type || m.unit) && <span className="text-xs text-nb-500">{[m.type, unitWords(m.unit)].filter(Boolean).join(' · ')}</span>}
                </div>
                {m.description ? <p className="mt-0.5 text-xs text-nb-400">{m.description}</p> : !m.known && <p className="mt-0.5 text-xs text-nb-500">Arriving; ikhnos does not describe it.</p>}
              </div>
              <span className="flex shrink-0 items-center gap-1">
                <CopyIconButton text={m.name} title="Copy the name" />
                {m.arriving && (
                  <button type="button" className="rounded p-1 text-nb-500 hover:bg-nb-900 hover:text-nb-200" title="Graph it in Prometheus" aria-label={`Graph ${m.name} in Prometheus`} onClick={() => onOpenMetric(m.name)} data-testid={`catalogue-open-${m.name}`}>
                    <ExternalLink size={ICON_SM} aria-hidden />
                  </button>
                )}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Disclosure>
  )
}
