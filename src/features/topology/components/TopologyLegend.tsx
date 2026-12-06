import { Info } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ICON_SM, SectionLabel } from '@/components/ui/primitives'
import { PodLegend } from '@/features/topology/components/Pods'
import { VERDICT_COLOR } from '@/features/topology/lib/mesh'

/** One line style, drawn the way the canvas draws it. */
function Line({ color, width = 1.8, dash }: { color: string; width?: number; dash?: string }) {
  return (
    <svg width="22" height="6" className="shrink-0" aria-hidden>
      <line x1="0" y1="3" x2="22" y2="3" stroke={color} strokeWidth={width} strokeDasharray={dash} />
    </svg>
  )
}

const Row = ({ swatch, label, title, quiet }: { swatch: ReactNode; label: string; title?: string; quiet?: boolean }) => (
  <span className={quiet ? 'flex items-center gap-2 whitespace-nowrap text-nb-500' : 'flex items-center gap-2 whitespace-nowrap'} title={title}>
    {swatch}
    {label}
  </span>
)

/** A kind of mark and its entries, side by side. */
const Group = ({ title, children }: { title: string; children: ReactNode }) => (
  <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
    <SectionLabel>{title}</SectionLabel>
    {children}
  </div>
)

const MESH: [keyof typeof VERDICT_COLOR, string, string][] = [
  ['encrypted', 'mTLS', 'Both ends are in the mesh and its policy is strict (or always on)'],
  ['permissive', 'Permissive or partial', 'Policy accepts plaintext, or only one end is in the mesh'],
  ['bypassed', 'Bypassed or off', 'A port skips the proxy, or the mesh has mutual TLS switched off'],
]

/** How long the legend stays after the pointer leaves it, so crossing the small gap to it, or a wobble, does not close it. */
const LINGER_MS = 250

/**
 * What the lines and cells on the canvas mean, behind a small "Legend" chip so it does not sit on the graph. It opens while the pointer
 * is over the chip (or the chip has keyboard focus, or is tapped) and goes away on its own once the pointer or focus leaves; Escape
 * closes it too. It lists only what is on the canvas at the moment (a mesh, measured cluster links, pods), grouped by kind, so a short
 * one stays short and a full one reads as a few columns instead of one long strip. Which tier a cluster is in is not here: each cluster
 * box already says it.
 */
export default function TopologyLegend(props: {
  groupBy: string
  mesh: boolean
  traffic: boolean
  connectionsOnly: boolean
  clusterLinks: boolean
  pods: boolean
}) {
  const [open, setOpen] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const show = () => {
    clearTimeout(timer.current)
    setOpen(true)
  }
  const hide = (now = false) => {
    clearTimeout(timer.current)
    if (now) setOpen(false)
    else timer.current = setTimeout(() => setOpen(false), LINGER_MS)
  }
  useEffect(() => () => clearTimeout(timer.current), [])
  return (
    <div
      className="relative"
      onMouseEnter={show}
      onMouseLeave={() => hide()}
      onFocus={show}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) hide(true)
      }}
      onKeyDown={(e) => {
        if (e.key === 'Escape') hide(true)
      }}
    >
      {open && (
        // Padding, not margin, between the panel and the chip, so the pointer never crosses a gap that is outside both.
        <div className="absolute bottom-full left-0 w-max pb-2">
          <LegendPanel {...props} />
        </div>
      )}
      <button
        type="button"
        onClick={show}
        className="topo-glass flex items-center gap-1.5 rounded-xl border border-nb-850 px-2.5 py-1.5 text-xs text-nb-400 hover:text-nb-200"
        aria-expanded={open}
        aria-label="Legend"
        title="What the colours and line styles mean"
        data-testid="legend-toggle"
      >
        <Info size={ICON_SM} /> Legend
      </button>
    </div>
  )
}

function LegendPanel({ groupBy, mesh, traffic, connectionsOnly, clusterLinks, pods }: Parameters<typeof TopologyLegend>[0]) {
  return (
    <div className="topo-glass flex max-w-[min(92vw,860px)] flex-wrap items-center gap-x-5 gap-y-2 rounded-xl border border-nb-850 px-4 py-2 text-xs text-nb-400" data-testid="legend">
      <Group title="Links">
        {traffic && <Row swatch={<Line color="#8a96a0" width={2.4} />} label="Seen in traffic" title="Traffic was seen on this link; the thicker, the busier" />}
        {traffic && <Row swatch={<Line color="#8a96a0" width={1.2} dash="2 5" />} label="Not seen" title="Declared or entered by a person, but no traffic seen" />}
        {connectionsOnly && (
          <Row swatch={<Line color="#8a96a0" width={1.2} dash="8 4" />} label="Connections only" title="Seen by conntrack only - no eBPF collector on that node, so there is no byte count or retransmit data behind it, connections only" />
        )}
        <Row
          swatch={<Line color="#98a4ae" width={1.5} />}
          label={`Across ${groupBy}s`}
          title="A lighter line marks a dependency that crosses a cluster boundary. It is a separate signal from the solid and dotted traffic styles."
        />
        <Row swatch={<Line color="#fbbf24" width={2} />} label="Some loss" title="1-5% of connection attempts fail (on a cluster link, the average measured loss). The line says how much on itself." />
        <Row swatch={<Line color="#f87171" width={2} />} label="Heavy loss" title="5% or more fail (on a cluster link, the average measured loss). The line says how much on itself." />
      </Group>
      {mesh && (
        <Group title="Service mesh">
          {MESH.map(([k, label, hint]) => (
            <Row key={k} swatch={<Line color={VERDICT_COLOR[k]} width={2.4} />} label={label} title={`${hint}. Inferred from configuration, not measured.`} />
          ))}
        </Group>
      )}
      {clusterLinks && (
        <Group title="Cluster links">
          <Row swatch={<Line color="#98a4ae" />} label="Measured link" title="Round trip and loss measured across the flows between two clusters - hover the line for the numbers. It turns amber or red, like any line, when its loss is high." />
        </Group>
      )}
      {pods && (
        <Group title="Pods">
          <PodLegend />
        </Group>
      )}
    </div>
  )
}
