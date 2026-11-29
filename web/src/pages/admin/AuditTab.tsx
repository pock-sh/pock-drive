import { useMemo, useState } from 'react'
import { useInfiniteQuery } from '@tanstack/react-query'
import { api, type EventFilters } from '../../api/client'
import { flatten, keys } from '../../api/queries'
import { EventRow } from '../../components/Activity'
import { Icon } from '../../components/Icon'
import { PrincipalPicker } from '../../components/PrincipalPicker'
import { Button, EmptyState, ErrorState, Select, Spinner, Switch, TextInput } from '../../components/ui'
import { EVENT_TYPES } from '../../lib/format'

export function AuditTab() {
  const [type, setType] = useState('')
  const [actor, setActor] = useState<{ id: string; name: string } | null>(null)
  const [nodeId, setNodeId] = useState('')
  const [routine, setRoutine] = useState(false)
  const [live, setLive] = useState(true)
  const filters: EventFilters = { type: type || undefined, actor_id: actor?.id, node_id: nodeId.trim() || undefined, include_routine: routine || undefined }

  const q = useInfiniteQuery({
    queryKey: [...keys.adminEvents, filters],
    queryFn: ({ pageParam }) => api.adminEvents({ ...filters, cursor: pageParam }),
    initialPageParam: null as string | null,
    getNextPageParam: (p) => p.next_cursor ?? undefined,
    // SSE invalidates this on every change; polling backs it up for events
    // that don't touch a node (sign-ins, token and group changes).
    refetchInterval: live ? 10_000 : false,
  })
  const events = useMemo(() => flatten(q.data), [q.data])

  return (
    <section className="panel">
      <div className="audit-filters">
        <Select value={type} onChange={(e) => setType(e.target.value)} aria-label="Event type">
          <option value="">All events</option>
          {EVENT_TYPES.map((t) => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </Select>
        {actor ? (
          <span className="chip">
            By {actor.name}
            <button type="button" aria-label="Clear person filter" onClick={() => setActor(null)}>
              <Icon name="x" size={12} />
            </button>
          </span>
        ) : (
          <div className="audit-actor">
            <PrincipalPicker allowGroups={false} allowAllStaff={false} placeholder="Filter by person" onPick={(p) => p.type === 'user' && setActor({ id: p.user.id, name: p.user.name })} />
          </div>
        )}
        <TextInput placeholder="Item id" value={nodeId} onChange={(e) => setNodeId(e.target.value)} aria-label="Filter by item id" className="audit-node" />
        <Switch checked={routine} onChange={setRoutine} label="Include routine" description="Views, listings, searches" />
        <Switch checked={live} onChange={setLive} label="Live" />
      </div>
      {q.isPending ? (
        <Spinner label="Loading audit log" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : events.length === 0 ? (
        <EmptyState icon="activity" title="No matching events" />
      ) : (
        <ol className="events audit-events">
          {events.map((e) => (
            <EventRow key={e.id} event={e} withNode showClient />
          ))}
        </ol>
      )}
      {q.hasNextPage && (
        <Button variant="ghost" busy={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
          Show earlier events
        </Button>
      )}
    </section>
  )
}
