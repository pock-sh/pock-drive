import { memo } from 'react'
import type { DriveEvent } from '../api/types'
import { actorName, channelLabel, describeEvent, formatDateTime, formatRelative } from '../lib/format'
import { Avatar, Badge } from './ui'

export const EventRow = memo(function EventRow({ event: e, withNode = false, showClient = false }: { event: DriveEvent; withNode?: boolean; showClient?: boolean }) {
  const override = e.actor.kind === 'admin_override'
  return (
    <li className={`event ${e.routine ? 'is-routine' : ''} ${override ? 'is-override' : ''}`}>
      <Avatar name={e.actor.kind === 'system' ? 'Pock Drive' : (e.actor.name ?? (e.actor.kind === 'link' ? 'Link' : '?'))} size={24} />
      <div className="event-main">
        <p className="event-text">
          <strong>{actorName(e)}</strong> {describeEvent(e, { withNode })}
        </p>
        <p className="event-meta">
          <time dateTime={e.at} title={formatDateTime(e.at)}>
            {formatRelative(e.at, undefined, { past: true })}
          </time>
          <Badge>{channelLabel(e.channel)}</Badge>
          {override && (
            <Badge tone="warn" icon="shield" title="An admin opened this without a grant. Audited.">
              Admin override
            </Badge>
          )}
          {showClient && e.client?.ip && (
            <span className="event-client" title={e.client.user_agent}>
              {e.client.ip}
            </span>
          )}
        </p>
      </div>
    </li>
  )
})
