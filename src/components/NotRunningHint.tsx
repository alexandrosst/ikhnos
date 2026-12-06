import clsx from 'clsx'
import { count } from '@/lib/present'

/**
 * Said next to a list that leaves out the services with no pods, so a missing service is never a mystery:
 * "2 services with no pods are hidden". Plain text and no action, because they are always hidden: one shows up on its
 * own once it has a pod. Nothing when there are none. The topology canvas and map do not say it: a service that is not
 * there is not a mystery on a picture, where the note was only noise.
 */
export function NotRunningHint({ hidden, className }: { hidden: number; className?: string }) {
  if (hidden === 0) return null
  return (
    <p className={clsx('text-xs text-nb-500', className)} data-testid="not-running-hint">
      {count(hidden, 'service')} with no pods {hidden === 1 ? 'is' : 'are'} hidden
    </p>
  )
}
