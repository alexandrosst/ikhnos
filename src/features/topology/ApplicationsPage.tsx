import { Plus } from 'lucide-react'
import { useState } from 'react'
import { ApplicationForm, ConfirmModal } from '@/components/forms'
import { OriginLine } from '@/components/entity/parts'
import { Button, ChipList, EmptyState, ICON_SM, PageHeader, Pill, Table, Td, Th } from '@/components/ui/primitives'
import { useColumnVisibility, type ColumnDef } from '@/features/topology/lib/columns'
import { originLabel } from '@/lib/present'
import type { Application } from '@/lib/types'
import { useTopology } from '@/store/topology'
import { useShowNotRunning } from '@/store/running'
import { shownServices } from '@/lib/running'
import { NotRunningHint } from '@/components/NotRunningHint'
import { matches, openOnClick, RowActions, ListToolbar } from './shared'
import { PAGE_ICON } from '@/lib/pageIcons'

const APPLICATION_COLUMNS: ColumnDef[] = [
  { key: 'description', label: 'Description' },
  { key: 'services', label: 'Services' },
  { key: 'devices', label: 'Devices' },
  { key: 'clusters', label: 'Clusters' },
  { key: 'grouped', label: 'Grouped by' },
]

export default function ApplicationsPage() {
  const { applications, services, devices, clusters, deleteApplication } = useTopology()
  const [q, setQ] = useState('')
  // The panel: an application to read (or edit straight away from the pencil), or a blank one to add.
  const [panel, setPanel] = useState<{ app: Application | null; edit: boolean } | null>(null)
  const [deleting, setDeleting] = useState<Application | null>(null)
  const columns = useColumnVisibility('applications')

  const rows = applications.filter((a) => matches(q, a.name, a.description))
  // An application's members and clusters are where it runs: a member with no running pod in its cluster is not counted
  // (it keeps its membership), so an application does not look as if it spanned clusters it does not run in.
  const showNotRunning = useShowNotRunning((s) => s.show)
  const members = shownServices(services, showNotRunning)

  return (
    <>
      <PageHeader
        title="Applications"
        description="Services and devices grouped into the things your users care about. Groupings are declared by you or accepted from a suggestion; no agent observes them."
        // An empty list has its own button in the empty state below; two of the same would be one too many.
        actions={
          applications.length === 0 ? undefined : (
            <Button variant="primary" onClick={() => setPanel({ app: null, edit: true })}>
              <Plus size={ICON_SM} /> Add application
            </Button>
          )
        }
      />
      <ListToolbar q={q} onQ={setQ} placeholder="Search applications…" columns={APPLICATION_COLUMNS} state={columns} empty={applications.length === 0} />
      {applications.length > 0 && <NotRunningHint hidden={services.filter((s) => s.applicationId).length - members.filter((s) => s.applicationId).length} className="-mt-2 mb-3" />}

      {applications.length === 0 ? (
        <EmptyState
          icon={PAGE_ICON.applications}
          title="No applications yet"
          description="No grouping exists yet. Discovery suggests one once agents report services, or create an application and assign services to it from the Services page."
          action={<Button variant="primary" onClick={() => setPanel({ app: null, edit: true })}><Plus size={ICON_SM} /> Add application</Button>}
        />
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Name</Th>
              {columns.isVisible('services') && <Th>Services</Th>}
              {columns.isVisible('devices') && <Th>Devices</Th>}
              {columns.isVisible('clusters') && <Th>Clusters</Th>}
              {columns.isVisible('grouped') && <Th>Grouped by</Th>}
              <Th className="sticky right-0 bg-nb-925" />
            </tr>
          </thead>
          <tbody>
            {rows.map((a) => {
              const mine = members.filter((s) => s.applicationId === a.id)
              const cIds = [...new Set(mine.map((s) => s.clusterId))]
              return (
                <tr key={a.id} className="group cursor-pointer hover:bg-nb-930/60" {...openOnClick(() => setPanel({ app: a, edit: false }))}>
                  <Td className="whitespace-nowrap">
                    <button className="font-medium text-nb-300 hover:text-accent" onClick={() => setPanel({ app: a, edit: false })}>{a.name}</button>
                    <OriginLine rec={a} />
                  </Td>
                  {columns.isVisible('description') && <Td className="max-w-xs truncate text-nb-400" title={a.description}>{a.description || <span className="text-nb-600">—</span>}</Td>}
                  {columns.isVisible('services') && <Td>{mine.length}</Td>}
                  {columns.isVisible('devices') && <Td>{devices.filter((d) => d.applicationId === a.id).reduce((s, d) => s + d.count, 0) || '—'}</Td>}
                  {columns.isVisible('clusters') && <Td><ChipList items={cIds.map((id) => clusters.find((c) => c.id === id)?.name).filter((n): n is string => !!n)} /></Td>}
                  {columns.isVisible('grouped') && <Td><Pill title={a.origin}>{originLabel(a.origin)}</Pill></Td>}
                  <Td className="sticky right-0 bg-nb-925 group-hover:bg-nb-930"><RowActions onEdit={() => setPanel({ app: a, edit: true })} onDelete={() => setDeleting(a)} /></Td>
                </tr>
              )
            })}
            {rows.length === 0 && (
              <tr><Td colSpan={2 + APPLICATION_COLUMNS.filter((c) => columns.isVisible(c.key)).length} className="py-8 text-center text-nb-500">No applications match “{q}”.</Td></tr>
            )}
          </tbody>
        </Table>
      )}

      {panel && (
        <ApplicationForm
          key={panel.app?.id ?? 'new'}
          initial={panel.app}
          edit={panel.edit}
          onClose={() => setPanel(null)}
          onDelete={panel.app ? () => { setDeleting(panel.app); setPanel(null) } : undefined}
        />
      )}
      {deleting && (
        <ConfirmModal
          title={`Delete ${deleting.name}?`}
          message="Its services are kept; they just stop belonging to an application."
          onConfirm={() => deleteApplication(deleting.id)}
          onClose={() => setDeleting(null)}
        />
      )}
    </>
  )
}
