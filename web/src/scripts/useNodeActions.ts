import { useQuery } from '@tanstack/react-query'
import { scriptKeys, scriptsApi, type NodeAction } from '../api/scripts'
import { useSession } from '../lib/session'

// The actions the signed-in person may see on a node (spec S-21): fetched once
// per open folder for the toolbar, the new menu and the folder menu, and for a
// row when its menu opens (the gate is the row's own). Nothing is asked when
// scripts are off.

const EMPTY: NodeAction[] = []

export function useScriptsOn(): boolean {
  return useSession().config?.scripts === true
}

export function useNodeActions(nodeId: string | null | undefined, enabled = true) {
  const on = useScriptsOn()
  const q = useQuery({
    queryKey: scriptKeys.nodeActions(nodeId ?? ''),
    queryFn: ({ signal }) => scriptsApi.nodeActions(nodeId!, signal),
    enabled: on && enabled && !!nodeId,
    staleTime: 30_000,
    // A folder with no scripts answers an empty list; a failure shows nothing rather than an error in the toolbar.
    retry: false,
  })
  const data = q.data
  const actions = !data || data.stopped ? EMPTY : data.actions
  return { actions, loading: q.isFetching }
}

export function inPlacement(actions: NodeAction[], placement: string): NodeAction[] {
  return actions.filter((a) => a.placement.includes(placement))
}
