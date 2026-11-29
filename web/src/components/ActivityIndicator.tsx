import { useEffect } from 'react'
import { NavLink, useLocation } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { keys } from '../api/queries'
import { failedCount, runningCount, useLiveActivity } from '../lib/running'
import { useUploader, useUploadTasks } from '../lib/uploads'
import { Icon } from './Icon'

/** Top bar: how many tasks are running, linking to /activity. Slow polling here; the page polls fast. */
export function ActivityIndicator() {
  const { manager } = useUploader()
  const tasks = useUploadTasks(manager)
  const { pathname } = useLocation()
  const live = useLiveActivity('mine', pathname === '/activity')
  const qc = useQueryClient()

  // A finished upload starts processing on the server: look now, not in 30 s.
  const done = tasks.filter((t) => t.status === 'done').length
  useEffect(() => {
    if (done > 0) void qc.invalidateQueries({ queryKey: keys.liveActivity() })
  }, [done, qc])

  const count = runningCount(tasks, live.data)
  const failed = failedCount(live.data)
  const label = [count > 0 ? `${count} running` : 'Nothing running', failed > 0 ? `${failed} failed` : null].filter(Boolean).join(', ')

  return (
    <NavLink
      to="/activity"
      className={({ isActive }) => `activity-ind ${count > 0 ? 'is-busy' : ''} ${failed > 0 && count === 0 ? 'is-failed' : ''} ${isActive ? 'is-active' : ''}`}
      aria-label={`Running tasks: ${label}`}
      title={`Running tasks: ${label}`}
    >
      <Icon name="activity" size={17} />
      {count > 0 && (
        <span className="activity-count" aria-hidden="true">
          {count > 99 ? '99+' : count}
        </span>
      )}
      {count === 0 && failed > 0 && <span className="activity-dot" aria-hidden="true" />}
    </NavLink>
  )
}
