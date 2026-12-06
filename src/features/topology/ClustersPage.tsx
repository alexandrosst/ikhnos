import { Plus } from 'lucide-react'
import { useState } from 'react'
import GoToAgents from '@/components/GoToAgents'
import { ClusterForm, ConfirmModal } from '@/components/forms'
import PlacementHint from '@/features/topology/components/PlacementHint'
import { DistroIcon, Place, ProviderIcon, WithIcon } from '@/components/ui/brand'
import { Button, CompletenessBadge, EmptyState, GuessDot, ICON_SM, PageHeader, StatusDot, Table, Td, Th, TierBadge } from '@/components/ui/primitives'
import { useColumnVisibility, type ColumnDef } from '@/features/topology/lib/columns'
import { OriginLine } from '@/components/entity/parts'
import { observation } from '@/lib/provenance'
import { shortVersion } from '@/lib/present'
import { completeness } from '@/lib/completeness'
import { useAutoPlaceClusters, usePlacementSuggestions } from '@/lib/usePlacement'
import { useWeakValue } from '@/store/rowEvidence'
import { useTopology } from '@/store/topology'
import { useShowNotRunning } from '@/store/running'
import { shownServices } from '@/lib/running'
import { NotRunningHint } from '@/components/NotRunningHint'
import type { Cluster } from '@/lib/types'
import { matches, openOnClick, RowActions, ListToolbar } from './shared'
import { PAGE_ICON } from '@/lib/pageIcons'

const CLUSTER_COLUMNS: ColumnDef[] = [
  { key: 'tier', label: 'Tier' },
  { key: 'distro', label: 'Distribution / provider' },
  { key: 'location', label: 'Location' },
  { key: 'nodes', label: 'Nodes' },
  { key: 'services', label: 'Services' },
  { key: 'discovered', label: 'Discovered' },
  { key: 'network', label: 'Pod / service CIDR' },
  { key: 'platform', label: 'CNI · ingress · storage' },
  { key: 'endpoints', label: 'API endpoint · exit IP' },
]

export default function ClustersPage() {
  const { clusters, nodes, services, dependencies, sites, deleteCluster } = useTopology()
  // This page shows and accepts placement hints, so it's a fair place to also resolve them silently.
  useAutoPlaceClusters()
  const placement = usePlacementSuggestions().byCluster
  const weak = useWeakValue('cluster')
  const [q, setQ] = useState('')
  // The panel: a cluster to read (or edit straight away from the pencil), or a blank one to add.
  const [panel, setPanel] = useState<{ cluster: Cluster | null; edit: boolean } | null>(null)
  const [deleting, setDeleting] = useState<Cluster | null>(null)
  const columns = useColumnVisibility('clusters', ['discovered', 'network', 'platform', 'endpoints'])

  const gaps = (c: Cluster) => completeness(c, nodes, services, dependencies).missing
  // The Services count is of the services that run there, like the canvas, unless the ones with no running pod are asked for.
  const showNotRunning = useShowNotRunning((s) => s.show)
  const counted = shownServices(services, showNotRunning)
  const rows = clusters.filter((c) => matches(q, c.name, c.distribution, c.provider, c.region, c.tier, sites.find((x) => x.id === c.siteId)?.name))

  return (
    <>
      <PageHeader
        title="Clusters"
        description="Kubernetes clusters across the cloud–edge continuum. Nodes and services belong to a cluster."
        // An empty list has its own button in the empty state below; two of the same would be one too many.
        actions={
          clusters.length === 0 ? undefined : (
            <Button variant="primary" onClick={() => setPanel({ cluster: null, edit: true })}>
              <Plus size={ICON_SM} /> Add cluster
            </Button>
          )
        }
      />
      <ListToolbar q={q} onQ={setQ} placeholder="Search clusters…" columns={CLUSTER_COLUMNS} state={columns} empty={clusters.length === 0} />
      {columns.isVisible('services') && <NotRunningHint hidden={services.length - counted.length} className="-mt-2 mb-3" />}

      {clusters.length === 0 ? (
        <EmptyState
          icon={PAGE_ICON.clusters}
          title="No cluster is connected or declared yet"
          description="Clusters appear here once an agent reports them. Start from Agents, or describe one by hand if nothing can run inside it."
          action={
            <div className="flex flex-wrap justify-center gap-2">
              <GoToAgents />
              <Button onClick={() => setPanel({ cluster: null, edit: true })}><Plus size={ICON_SM} /> Add manually</Button>
            </div>
          }
        />
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Name</Th>
              {columns.isVisible('tier') && <Th>Tier</Th>}
              {columns.isVisible('distro') && <Th>Distribution / provider</Th>}
              {columns.isVisible('location') && <Th>Location</Th>}
              {columns.isVisible('nodes') && <Th>Nodes</Th>}
              {columns.isVisible('services') && <Th>Services</Th>}
              {columns.isVisible('discovered') && <Th>Discovered</Th>}
              {columns.isVisible('network') && <Th>Pod / service CIDR</Th>}
              {columns.isVisible('platform') && <Th>CNI · ingress · storage</Th>}
              {columns.isVisible('endpoints') && <Th>API endpoint · exit IP</Th>}
              <Th>Status</Th>
              <Th className="sticky right-0 bg-nb-925" />
            </tr>
          </thead>
          <tbody>
            {rows.map((c) => {
              const obs = observation(c)
              const chip = (attr: string, field?: string) => {
                const w = weak(c as never, attr, field)
                return w ? <GuessDot level={w.level} why={w.why} /> : null
              }
              return (
              <tr key={c.id} className="group cursor-pointer hover:bg-nb-930/60" {...openOnClick(() => setPanel({ cluster: c, edit: false }))}>
                <Td className="whitespace-nowrap">
                  <button className="font-medium text-nb-300 hover:text-accent" onClick={() => setPanel({ cluster: c, edit: false })}>{c.name}</button>
                  <OriginLine rec={c} createdAt={c.createdAt} />
                  {c.source === 'discovered' && gaps(c).length > 0 && <div className="mt-0.5 text-xs text-warn">No {gaps(c).join(' or ')} yet</div>}
                </Td>
                {columns.isVisible('tier') && (
                  <Td>
                    <span className="inline-flex items-center"><TierBadge tier={c.tier} />{chip('tier')}</span>
                  </Td>
                )}
                {columns.isVisible('distro') && (
                  <Td>
                    <span className="inline-flex items-center">
                      <WithIcon icon={<DistroIcon distribution={c.distribution} />}>
                        <span title={c.version}>{c.distribution || '—'} <span className="text-nb-500">{shortVersion(c.version)}</span></span>
                      </WithIcon>
                      {chip('distribution')}
                    </span>
                    {c.provider && (
                      <div className="mt-0.5 flex items-center gap-1.5 text-xs text-nb-500">
                        <WithIcon icon={<ProviderIcon provider={c.provider} />}><span className="inline-flex items-center">{c.provider}{chip('provider')}</span></WithIcon>
                      </div>
                    )}
                  </Td>
                )}
                {columns.isVisible('location') && (
                  <Td>
                    {(() => {
                      const site = sites.find((x) => x.id === c.siteId)
                      return (
                        <div>
                          <span className="inline-flex items-center"><Place site={site} fallback={c.region} />{!site && chip('region')}</span>
                          {site && <div className="whitespace-nowrap pl-[26px] text-xs text-nb-500">{site.name}</div>}
                                                    {!site && <PlacementHint compact suggestion={placement.get(c.id)} egressIp={c.egressIp} />}
                        </div>
                      )
                    })()}
                  </Td>
                )}
                {columns.isVisible('nodes') && <Td>{nodes.filter((n) => n.clusterId === c.id).length}</Td>}
                {columns.isVisible('services') && <Td>{counted.filter((w) => w.clusterId === c.id).length}</Td>}
                {columns.isVisible('discovered') && <Td><CompletenessBadge compact c={completeness(c, nodes, services, dependencies)} /></Td>}
                {columns.isVisible('network') && (
                  <Td>
                    <div className="font-mono text-xs text-nb-300">{c.podCidr || '—'}</div>
                    <div className="font-mono text-xs text-nb-500">{c.serviceCidr || '—'}</div>
                  </Td>
                )}
                {columns.isVisible('platform') && (
                  <Td>
                    <div className="text-sm text-nb-300">{[c.cni, c.ingress].filter(Boolean).join(' · ') || '—'}</div>
                    <div className="text-xs text-nb-500">{(c.storageClasses ?? []).join(', ') || '—'}</div>
                  </Td>
                )}
                {columns.isVisible('endpoints') && (
                  <Td>
                    <div className="font-mono text-xs text-nb-300">{c.apiEndpoint || '—'}</div>
                    <div className="font-mono text-xs text-nb-500">{c.egressIp || '—'}</div>
                  </Td>
                )}
                <Td><StatusDot status={c.status} withLabel notCurrent={obs && obs.kind !== 'live' ? (obs.reason ?? obs.label) : undefined} /></Td>
                <Td className="sticky right-0 bg-nb-925 group-hover:bg-nb-930"><RowActions onEdit={() => setPanel({ cluster: c, edit: true })} onDelete={() => setDeleting(c)} /></Td>
              </tr>
              )
            })}
            {rows.length === 0 && (
              <tr>
                <Td colSpan={3 + CLUSTER_COLUMNS.filter((c) => columns.isVisible(c.key)).length} className="py-8 text-center text-nb-500" >No clusters match “{q}”.</Td>
              </tr>
            )}
          </tbody>
        </Table>
      )}

      {panel && (
        <ClusterForm
          key={panel.cluster?.id ?? 'new'}
          initial={panel.cluster}
          edit={panel.edit}
          onClose={() => setPanel(null)}
          onDelete={panel.cluster ? () => { setDeleting(panel.cluster); setPanel(null) } : undefined}
        />
      )}
      {deleting && (
        <ConfirmModal
          title={`Delete ${deleting.name}?`}
          message="This also removes the cluster's nodes and services, and any dependencies that involve them."
          onConfirm={() => deleteCluster(deleting.id)}
          onClose={() => setDeleting(null)}
        />
      )}
    </>
  )
}
