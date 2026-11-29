import type { DriveNode } from '../api/types'
import { pinnable, usePinActions, usePinned } from '../lib/pins'
import { Button, IconButton } from './ui'

/** Pin / unpin a folder to the sidebar. Renders nothing for files, the root, or when pins aren't available. */
export function PinButton({ node, compact = false }: { node: DriveNode; compact?: boolean }) {
  const { available, pinned } = usePinned(node.id)
  const { toggle } = usePinActions()
  if (!available || !pinnable(node)) return null
  const label = pinned ? 'Unpin from sidebar' : 'Pin to sidebar'
  if (compact) {
    return <IconButton icon={pinned ? 'pin-filled' : 'pin'} label={label} pressed={pinned} onClick={() => void toggle(node, pinned)} />
  }
  return (
    <Button size="s" variant="ghost" icon={pinned ? 'pin-filled' : 'pin'} aria-pressed={pinned} onClick={() => void toggle(node, pinned)}>
      {pinned ? 'Unpin' : 'Pin'}
    </Button>
  )
}
