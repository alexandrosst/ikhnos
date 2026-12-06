import { create } from 'zustand'

// Whether to show the services with no running pods (see isRunning in lib/running.ts). Off by default: a workload left off
// on purpose in a cluster is not a service of that cluster. One choice for the whole page (topology, map, the lists,
// search), so the Services table never disagrees with the graph; kept in this browser like the legend and the columns.
const KEY = 'ikhnos:show-not-running'

function read(): boolean {
  try {
    return localStorage.getItem(KEY) === '1'
  } catch {
    return false
  }
}

interface ShowNotRunning {
  show: boolean
  setShow: (show: boolean) => void
}

export const useShowNotRunning = create<ShowNotRunning>((set) => ({
  show: read(),
  setShow: (show) => {
    try {
      if (show) localStorage.setItem(KEY, '1')
      else localStorage.removeItem(KEY)
    } catch {
      /* private mode: the choice just isn't remembered */
    }
    set({ show })
  },
}))
