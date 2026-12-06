import { Plus } from 'lucide-react'
import { useState } from 'react'
import GoToAgents from '@/components/GoToAgents'
import { ConfirmModal, ServiceForm } from '@/components/forms'
import { GoneRecords } from '@/components/Observations'
import { Button, ChipList, EmptyState, ClearableChip, GuessDot, ICON_SM, PageHeader, Pill, Select, StatusDot, Table, Td, Th } from '@/components/ui/primitives'
import { useColumnVisibility, type ColumnDef } from '@/features/topology/lib/columns'
import { OriginLine } from '@/components/entity/parts'
import { observation } from '@/lib/provenance'
import { useQueryParams } from '@/lib/useQueryParams'
import { useWeakValue } from '@/store/rowEvidence'
import { useTopology } from '@/store/topology'
import { useShowNotRunning } from '@/store/running'
import { notRunningCount, shownServices } from '@/lib/running'
import { NotRunningHint, NotRunningToggle } from '@/components/NotRunningHint'
import type { Service } from '@/lib/types'
import { matches, openOnClick, RowActions, ListToolbar, ServiceTraits } from './shared'
import { PAGE_ICON } from '@/lib/pageIcons'

const SERVICE_COLUMNS: ColumnDef[] = [
  { key: 'cluster', label: 'Cluster' },
  { key: 'application', label: 'Application' },
  { key: 'kind', label: 'Kind' },
  { key: 'runsOn', label: 'Runs on' },
  { key: 'calls', label: 'Calls' },
]

export default function ServicesPage() {
  const { clusters, nodes, services, dependencies, applications, deleteService } = useTopology()
  const weak = useWeakValue('service')
  const [q, setQ] = useState('')
  const columns = useColumnVisibility('services')
  // The cluster and namespace filters live in the address (?cluster=…&namespace=…), so the Namespaces page can link here and a filtered view can be shared.
  const [sp, setParams] = useQueryParams()
  const wantCluster = sp.get('cluster') ?? ''
  const clusterFilter = clusters.some((c) => c.id === wantCluster) ? wantCluster : ''
  const nsFilter = sp.get('namespace') ?? ''
  const setParam = (k: string, v: string) => setParams({ [k]: v })
  // The panel: a service to read (or edit straight away from the pencil), or a blank one to add.
  const [panel, setPanel] = useState<{ service: Service | null; edit: boolean } | null>(null)
  const [deleting, setDeleting] = useState<Service | null>(null)

  const clusterName = (id: string) => clusters.find((c) => c.id === id)?.name ?? '—'
  const nodeName = (id: string) => nodes.find((n) => n.id === id)?.name ?? id
  const matching = services.filter(
    (w) => (!clusterFilter || w.clusterId === clusterFilter) && (!nsFilter || w.namespace === nsFilter) && matches(q, w.name, w.namespace, w.image, clusterName(w.clusterId), applications.find((a) => a.id === w.applicationId)?.name),
  )
  // A workload with no running pod in its cluster is left out unless asked for (see isRunning), like on the canvas.
  const showNotRunning = useShowNotRunning((s) => s.show)
  const rows = shownServices(matching, showNotRunning)
  const notRunning = notRunningCount(services)

  return (
    <>
      <PageHeader
        title="Services"
        description="Microservices and applications, where they run, and which other services they call."
        // With no cluster there is nothing to add to: the empty state below points to Agents instead of offering a button that cannot work.
        actions={
          clusters.length === 0 ? undefined : (
            <Button variant="primary" onClick={() => setPanel({ service: null, edit: true })}>
              <Plus size={ICON_SM} /> Add service
            </Button>
          )
        }
      />
      <ListToolbar q={q} onQ={setQ} placeholder="Search services by name, namespace, image…" columns={SERVICE_COLUMNS} state={columns} empty={services.length === 0}>
        <Select className="w-56" value={clusterFilter} onChange={(e) => setParam('cluster', e.target.value)} aria-label="Cluster">
          <option value="">All clusters</option>
          {clusters.map((c) => (
            <option key={c.id} value={c.id}>{c.name}</option>
          ))}
        </Select>
        {nsFilter && (
          <ClearableChip onClear={() => setParam('namespace', '')} testId="namespace-filter" label={`Namespace ${nsFilter}: clear this filter`}>Namespace {nsFilter}</ClearableChip>
        )}
        {notRunning > 0 && <NotRunningToggle total={notRunning} />}
      </ListToolbar>
      <NotRunningHint hidden={matching.length - rows.length} className="-mt-2 mb-3" />

      {services.length === 0 ? (
        <EmptyState
          icon={PAGE_ICON.services}
          title="No service is known yet"
          action={!clusters.length ? <GoToAgents /> : undefined}
          description={clusters.length ? 'No service is on record for these clusters. Connect an agent that reads at the Services access level, or add one by hand.' : 'No cluster is connected or declared yet. Start from Agents: once a cluster is connected, its agent reports its services. Or add a cluster by hand first.'} />
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Name</Th>
              {columns.isVisible('cluster') && <Th>Cluster</Th>}
              {columns.isVisible('application') && <Th>Application</Th>}
              {columns.isVisible('kind') && <Th>Kind</Th>}
              {columns.isVisible('runsOn') && <Th>Runs on</Th>}
              {columns.isVisible('calls') && <Th>Calls</Th>}
              <Th>Status</Th>
              <Th className="sticky right-0 bg-nb-925" />
            </tr>
          </thead>
          <tbody>
            {rows.map((w) => (
              <tr key={w.id} className="group cursor-pointer hover:bg-nb-930/60" {...openOnClick(() => setPanel({ service: w, edit: false }))}>
                <Td className="whitespace-nowrap">
                  <button className="font-medium text-nb-300 hover:text-accent" onClick={() => setPanel({ service: w, edit: false })}>{w.name}</button>
                  <OriginLine rec={w} createdAt={w.createdAt} />
                </Td>
                {columns.isVisible('cluster') && (
                  <Td className="whitespace-nowrap">
                    {clusterName(w.clusterId)}
                    <div className="text-xs text-nb-500" title="Namespace">{w.namespace}</div>
                  </Td>
                )}
                {columns.isVisible('application') && (
                  <Td className="whitespace-nowrap text-nb-400">
                    <span className="inline-flex items-center">
                      {applications.find((a) => a.id === w.applicationId)?.name ?? '—'}
                      {(() => { const g = w.applicationId ? weak(w as never, 'applicationId') : undefined; return g ? <GuessDot level={g.level} why={g.why} /> : null })()}
                    </span>
                  </Td>
                )}
                {columns.isVisible('kind') && (
                  <Td>
                    <Pill>{w.kind}</Pill>
                    <div className="mt-1 font-mono text-xs text-nb-500">{w.image || '—'} · ×{w.replicas}</div>
                    <ServiceTraits w={w} nodeName={nodeName} />
                  </Td>
                )}
                {columns.isVisible('runsOn') && <Td><ChipList items={w.nodeIds.map(nodeName)} /></Td>}
                {columns.isVisible('calls') && <Td>{dependencies.filter((d) => d.from === w.id).length}</Td>}
                <Td>{(() => { const o = observation(w); return <StatusDot status={w.status} withLabel notCurrent={o && o.kind !== 'live' ? (o.reason ?? o.label) : undefined} /> })()}</Td>
                <Td className="sticky right-0 bg-nb-925 group-hover:bg-nb-930"><RowActions onEdit={() => setPanel({ service: w, edit: true })} onDelete={() => setDeleting(w)} /></Td>
              </tr>
            ))}
            {rows.length === 0 && (
              <tr><Td colSpan={3 + SERVICE_COLUMNS.filter((c) => columns.isVisible(c.key)).length} className="py-8 text-center text-nb-500">No services match your filters.</Td></tr>
            )}
          </tbody>
        </Table>
      )}
      <GoneRecords kinds={['service', 'namespace']} className="mt-8" />

      {panel && (
        <ServiceForm
          key={panel.service?.id ?? 'new'}
          initial={panel.service}
          edit={panel.edit}
          defaultClusterId={clusterFilter || undefined}
          onClose={() => setPanel(null)}
          onDelete={panel.service ? () => { setDeleting(panel.service); setPanel(null) } : undefined}
        />
      )}
      {deleting && (
        <ConfirmModal
          title={`Delete ${deleting.name}?`}
          message="Dependencies to and from this service are removed as well."
          onConfirm={() => deleteService(deleting.id)}
          onClose={() => setDeleting(null)}
        />
      )}
    </>
  )
}
