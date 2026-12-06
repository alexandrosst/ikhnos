import clsx from 'clsx'
import { Checkbox } from '@/components/ui/primitives'
import { count } from '@/lib/present'
import { useShowNotRunning } from '@/store/running'

/**
 * Said next to a list or graph that leaves out the services with no running pods, so a missing service is never a
 * mystery: "2 services with no running pods are hidden. Show them". Nothing while they are shown, or when there are none.
 */
export function NotRunningHint({ hidden, className }: { hidden: number; className?: string }) {
  const show = useShowNotRunning((s) => s.show)
  const setShow = useShowNotRunning((s) => s.setShow)
  if (show || hidden === 0) return null
  return (
    <p className={clsx('text-xs text-nb-500', className)} data-testid="not-running-hint">
      {count(hidden, 'service')} with no running pods {hidden === 1 ? 'is' : 'are'} hidden.{' '}
      <button className="text-accent hover:underline" onClick={() => setShow(true)} data-testid="not-running-show">Show them</button>
    </p>
  )
}

/** The toggle itself, as a checkbox row for a filter menu or a list's toolbar: "Show services with no running pods (N)". */
export function NotRunningToggle({ total, className }: { total: number; className?: string }) {
  const show = useShowNotRunning((s) => s.show)
  const setShow = useShowNotRunning((s) => s.setShow)
  return (
    <label className={clsx('flex cursor-pointer items-center gap-2 text-sm text-nb-300', className)} title="Workloads that want no replica, or whose pods never got a node in this cluster. A workload whose pods crash on a node is running, and always shown.">
      <Checkbox checked={show} onChange={(e) => setShow(e.target.checked)} data-testid="filter-not-running" />
      <span className="min-w-0 flex-1">Show services with no running pods ({total})</span>
    </label>
  )
}
