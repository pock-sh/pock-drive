import { useSession } from '../lib/session'
import { formatRelative } from '../lib/format'
import { Icon } from './Icon'

/** Shown while an admin (or the guard) has paused the person's changes: reading still works. */
export function PausedBanner() {
  const { me } = useSession()
  const at = me.user.writes_paused_at
  if (!at) return null
  return (
    <div className="paused-banner" role="status">
      <Icon name="lock" size={16} />
      <span>
        <strong>Your changes are paused</strong> (since {formatRelative(at)}). You can still open, preview and download everything you could before, but you can’t upload, edit,
        move or delete anything. Ask a drive admin to resume them.
      </span>
    </div>
  )
}
