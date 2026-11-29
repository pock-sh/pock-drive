import { memo, useEffect, useMemo, useRef, useState, type DragEvent as ReactDragEvent, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode, Tag } from '../api/types'
import { hasMod } from '../lib/keys'
import { clickSelect, selectOnly, type Selection } from '../lib/selection'
import { NO_VALUE, groupByTag, isSingle, patchTags, planMove, valuesOf, type TagGroup } from '../lib/tagview'
import { CardMedia } from './FileList'
import { Icon } from './Icon'
import { Menu, type MenuAnchor, type MenuItem } from './Menu'
import { GroupHeading, ValueChip } from './TagColumns'
import { refreshTagged, taggable } from './Tags'
import { toast } from './Toast'

// The board: a column per value of the grouped property, "No value" last. A
// node with several values has a card in each of their columns. Moving a
// card changes only the value it stands for (`remove` + `add`), unless the
// node has just that one, the value is inherited or the name is `single`
// (then `set`: an own value, which shadows a folder's). Dropping on "No
// value" removes that value. Moves show at once and roll back if the server
// refuses; a card with a write in flight can't be moved again until it
// settles. Each card's "Move to…" menu does the same from the keyboard.

/** Values the board offers as (empty) columns besides those on its cards. */
const VOCAB_VALUES = 24

export interface TagBoardProps {
  nodes: DriveNode[]
  /** The property grouped by. */
  name: string
  label: string
  onOpen: (n: DriveNode) => void
  selection?: Selection
  onSelectionChange?: (s: Selection) => void
  onContextMenu?: (pos: { x: number; y: number }, node: DriveNode) => void
  /** Where to look up the property's other values for empty columns (none: the whole drive). */
  folderId?: string
}

/** The node's tags as the board shows them until the server's own come back. */
type Move = { tags: Tag[]; settled: boolean }
/** One card being dragged: its node and the column (group key) it stands in. */
type Drag = { id: string; from: string; inherited: boolean; inheritedFrom?: string }

const MOVE_TYPE = 'application/x-pock-board-card'

/** Why a card can't go to "No value": its value comes from a folder. */
function inheritedReason(folder?: string) {
  return `The value comes from ${folder ? `the folder “${folder}”` : 'a folder above'}. Pick another value to set one on this item instead.`
}

export function canMove(n: DriveNode) {
  return n.can.write && taggable(n) && !n.trashed_at
}

/** The node's tag standing for this column, if any. */
function valueIn(n: DriveNode, name: string, key: string): Tag | undefined {
  return key === NO_VALUE ? undefined : valuesOf(n, name).find((t) => t.value!.toLowerCase() === key)
}

export function TagBoard({ nodes, name, label, onOpen, selection, onSelectionChange, onContextMenu, folderId }: TagBoardProps) {
  const qc = useQueryClient()
  const [moves, setMoves] = useState<ReadonlyMap<string, Move>>(new Map())
  const [drag, setDrag] = useState<Drag | null>(null)
  const [over, setOver] = useState<string | null>(null)
  const [arrived, setArrived] = useState<string | null>(null)
  const [said, setSaid] = useState('')
  const vocab = useQuery({
    queryKey: keys.tagValues(name, '', folderId),
    queryFn: ({ signal }) => api.tagValues(name, undefined, folderId, signal),
    staleTime: 60_000,
  })
  const rules = useQuery({ queryKey: keys.tagRules, queryFn: ({ signal }) => api.tagRules(signal), staleTime: 5 * 60_000 })
  const single = isSingle(rules.data?.items ?? [], name)
  // Read inside async moves, so a second move sees the first one's state.
  const movesRef = useRef(moves)
  movesRef.current = moves

  // Fresh data from the server replaces moves it has confirmed.
  const seen = useRef(nodes)
  useEffect(() => {
    if (seen.current === nodes) return
    seen.current = nodes
    setMoves((m) => {
      if (![...m.values()].some((x) => x.settled)) return m
      return new Map([...m].filter(([, x]) => !x.settled))
    })
  }, [nodes])

  const shown = useMemo(() => nodes.map((n) => (moves.has(n.id) ? { ...n, tags: moves.get(n.id)!.tags } : n)), [nodes, moves])
  const extra = useMemo(() => (vocab.data?.values ?? []).slice(0, VOCAB_VALUES).map((v) => v.value), [vocab.data])
  const groups = useMemo(() => groupByTag(shown, name, extra), [shown, name, extra])
  const ids = useMemo(() => [...new Set(groups.flatMap((g) => g.nodes.map((n) => n.id)))], [groups])
  const byId = useMemo(() => new Map(shown.map((n) => [n.id, n])), [shown])
  const pending = (id: string) => movesRef.current.get(id)?.settled === false

  const move = async (n: DriveNode, from: string, to: TagGroup) => {
    // One write at a time per node: its rollback must restore what was really there.
    if (pending(n.id)) return
    const plan = planMove(n, name, from, to.value, single)
    if (!plan) return
    if ('inheritedFrom' in plan) return void toast(inheritedReason(plan.inheritedFrom.name), { tone: 'danger' })
    const id = n.id
    setMoves((m) => new Map(m).set(id, { tags: patchTags(n, name, plan.body).tags ?? [], settled: false }))
    setArrived(id)
    const where = to.value === null ? 'No value' : to.value
    try {
      await api.applyTags([id], plan.body)
      setMoves((m) => {
        const cur = m.get(id)
        return cur ? new Map(m).set(id, { ...cur, settled: true }) : m
      })
      setSaid(`Moved ${n.name} to ${where}`)
      void qc.invalidateQueries({ queryKey: keys.nodeTags(id) })
      void qc.invalidateQueries({ queryKey: keys.node(id) })
      if (n.parent_id) void qc.invalidateQueries({ queryKey: keys.children(n.parent_id) })
      refreshTagged(qc, [n])
    } catch (e) {
      setMoves((m) => {
        const next = new Map(m)
        next.delete(id)
        return next
      })
      setSaid(`${n.name} wasn’t moved`)
      toast(errorMessage(e), { tone: 'danger' })
    }
  }

  const dragged = drag ? byId.get(drag.id) : undefined
  const refusal = (g: TagGroup) => (drag && g.value === null && drag.inherited ? inheritedReason(drag.inheritedFrom) : null)

  const onDragStart = (e: ReactDragEvent, n: DriveNode, from: string) => {
    if (!canMove(n) || pending(n.id)) return void e.preventDefault()
    const v = valueIn(n, name, from)
    try {
      e.dataTransfer.setData(MOVE_TYPE, n.id)
      e.dataTransfer.effectAllowed = 'move'
    } catch {
      // jsdom and some browsers refuse custom types; the drag lives in state anyway.
    }
    setDrag({ id: n.id, from, inherited: !!v?.inherited_from, inheritedFrom: v?.inherited_from?.name })
  }
  const endDrag = () => {
    setDrag(null)
    setOver(null)
  }
  const colHandlers = (g: TagGroup) => ({
    onDragEnter: (e: ReactDragEvent) => {
      if (!drag) return
      e.preventDefault()
      setOver(g.key)
    },
    onDragOver: (e: ReactDragEvent) => {
      if (!drag) return
      e.preventDefault()
      const refused = !!refusal(g) || g.key === drag.from
      if (e.dataTransfer) e.dataTransfer.dropEffect = refused ? 'none' : 'move'
      if (over !== g.key) setOver(g.key)
    },
    onDragLeave: (e: ReactDragEvent) => {
      if (!(e.currentTarget as Node).contains(e.relatedTarget as Node | null)) setOver((o) => (o === g.key ? null : o))
    },
    onDrop: (e: ReactDragEvent) => {
      if (!drag) return
      e.preventDefault()
      e.stopPropagation()
      const d = drag
      const n = byId.get(d.id)
      const refused = refusal(g)
      endDrag()
      if (!n || g.key === d.from) return
      if (refused) return void toast(refused, { tone: 'danger' })
      void move(n, d.from, g)
    },
  })

  const onCardClick = (e: ReactMouseEvent, n: DriveNode) => {
    if (!selection || !onSelectionChange) return
    onSelectionChange(clickSelect(selection, ids, n.id, { shift: e.shiftKey, toggle: hasMod(e) }))
  }

  return (
    <div className={`board ${drag ? 'is-dragging' : ''}`} role="region" aria-label={label}>
      <div className="board-cols">
        {groups.map((g) => {
          const refused = drag && over === g.key ? refusal(g) : null
          const isOver = !!drag && over === g.key && g.key !== drag.from
          return (
            <section
              key={g.key || '\u0000none'}
              className={`board-col ${g.value === null ? 'is-none' : ''} ${isOver ? (refused ? 'is-refused' : 'is-over') : ''}`}
              aria-label={g.value === null ? `No value, ${g.nodes.length}` : `${g.value}, ${g.nodes.length}`}
              data-board-col={g.key}
              {...colHandlers(g)}
            >
              <header className="board-col-head" title={g.value === null ? 'Items without this property. A value that comes from a folder can’t be moved here.' : undefined}>
                <GroupHeading group={{ value: g.value, tag: g.tag, count: g.nodes.length }} />
              </header>
              <ul className="board-cards">
                {g.nodes.map((n) => (
                  <BoardCard
                    key={`${g.key}\u0000${n.id}`}
                    node={n}
                    name={name}
                    group={g}
                    groups={groups}
                    selected={!!selection?.selected.has(n.id)}
                    pending={moves.get(n.id)?.settled === false}
                    arrived={arrived === n.id}
                    dragging={drag?.id === n.id && drag.from === g.key}
                    onDragStart={onDragStart}
                    onDragEnd={endDrag}
                    onClick={onCardClick}
                    onOpen={onOpen}
                    onMove={(to) => void move(n, g.key, to)}
                    onContextMenu={
                      onContextMenu &&
                      ((e) => {
                        e.preventDefault()
                        if (selection && onSelectionChange && !selection.selected.has(n.id)) onSelectionChange(selectOnly(n.id))
                        onContextMenu({ x: e.clientX, y: e.clientY }, n)
                      })
                    }
                  />
                ))}
                {g.nodes.length === 0 && <li className="board-empty">{drag ? 'Drop here' : 'Nothing yet'}</li>}
              </ul>
              {refused && (
                <p className="board-refused" role="note">
                  <Icon name="x-circle" size={14} />
                  {refused}
                </p>
              )}
            </section>
          )
        })}
      </div>
      <span className="sr-only" role="status">
        {said}
      </span>
      {dragged && <span className="sr-only">Moving {dragged.name}</span>}
    </div>
  )
}

const BoardCard = memo(function BoardCard({
  node: n,
  name,
  group,
  groups,
  selected,
  pending,
  arrived,
  dragging,
  onDragStart,
  onDragEnd,
  onClick,
  onOpen,
  onMove,
  onContextMenu,
}: {
  node: DriveNode
  name: string
  group: TagGroup
  groups: TagGroup[]
  selected: boolean
  pending: boolean
  arrived: boolean
  dragging: boolean
  onDragStart: (e: ReactDragEvent, n: DriveNode, from: string) => void
  onDragEnd: () => void
  onClick: (e: ReactMouseEvent, n: DriveNode) => void
  onOpen: (n: DriveNode) => void
  onMove: (to: TagGroup) => void
  onContextMenu?: (e: ReactMouseEvent) => void
}) {
  const movable = canMove(n) && !pending
  const value = valueIn(n, name, group.key)
  const inherited = !!value?.inherited_from
  const others = valuesOf(n, name).filter((t) => t !== value)
  // Up to two other properties, so a card says a little more than its name.
  const props = (n.tags ?? []).filter((t) => t.value !== undefined && t.name !== name).slice(0, 2)
  const from = value?.inherited_from?.name ? `the folder “${value.inherited_from.name}”` : 'a folder above'
  const title = !canMove(n)
    ? 'You can’t change the tags on this item'
    : pending
      ? 'Saving…'
      : inherited
        ? `${name} comes from ${from}. Moving this card sets the item’s own value instead, which takes over from the folder’s.`
        : undefined
  const onKeyDown = (e: ReactKeyboardEvent) => {
    if (e.target !== e.currentTarget) return
    if (e.key === 'Enter') {
      e.preventDefault()
      onOpen(n)
    }
  }
  return (
    <li
      className={`bcard ${selected ? 'is-selected' : ''} ${pending ? 'is-pending' : ''} ${arrived ? 'is-arrived' : ''} ${dragging ? 'is-dragging' : ''} ${canMove(n) ? '' : 'is-locked'}`}
      draggable={movable ? true : undefined}
      aria-roledescription={movable ? 'Draggable card' : undefined}
      aria-label={`${n.name}${inherited ? `, ${name} from ${value?.inherited_from?.name ?? 'a folder above'}` : ''}${others.length ? `, also ${others.map((t) => t.value).join(', ')}` : ''}`}
      tabIndex={0}
      title={title}
      data-card={n.id}
      data-col={group.key}
      onDragStart={movable ? (e) => onDragStart(e, n, group.key) : undefined}
      onDragEnd={movable ? onDragEnd : undefined}
      onClick={(e) => onClick(e, n)}
      onDoubleClick={() => onOpen(n)}
      onKeyDown={onKeyDown}
      onContextMenu={onContextMenu}
    >
      <div className="bcard-media">
        <CardMedia node={n} />
      </div>
      <div className="bcard-body">
        <span className="bcard-name">{n.name}</span>
        {(props.length > 0 || inherited || others.length > 0) && (
          <span className="bcard-tags">
            {inherited && value && <ValueChip tag={value} />}
            {others.length > 0 && <span className="tv-more" title={`Also ${others.map((t) => t.value).join(', ')}`}>+{others.length} {leafWord(name)}</span>}
            {props.map((t) => (
              <ValueChip key={t.tag} tag={t} withName />
            ))}
          </span>
        )}
      </div>
      {canMove(n) ? <MoveMenu node={n} name={name} group={group} groups={groups} disabled={pending} onMove={onMove} /> : <Icon name="lock" size={13} className="bcard-lock" aria-hidden="true" />}
    </li>
  )
})

function leafWord(name: string) {
  return name.slice(name.lastIndexOf('.') + 1)
}

/** The keyboard way to move a card: every other column, by name. */
function MoveMenu({
  node: n,
  name,
  group,
  groups,
  disabled,
  onMove,
}: {
  node: DriveNode
  name: string
  group: TagGroup
  groups: TagGroup[]
  disabled: boolean
  onMove: (to: TagGroup) => void
}) {
  const btn = useRef<HTMLButtonElement>(null)
  const [anchor, setAnchor] = useState<MenuAnchor | null>(null)
  const value = valueIn(n, name, group.key)
  const inherited = !!value?.inherited_from
  const items: MenuItem[] = groups
    .filter((g) => g.key !== group.key)
    .map((g) =>
      g.value === null
        ? { label: 'No value', icon: 'x' as const, disabled: inherited, hint: inherited ? inheritedReason(value?.inherited_from?.name) : undefined, onSelect: () => onMove(g) }
        : { label: g.value, icon: 'tag' as const, onSelect: () => onMove(g) },
    )
  return (
    <>
      <button
        ref={btn}
        type="button"
        className="bcard-move"
        aria-label={`Move ${n.name} to…`}
        title={disabled ? 'Saving…' : 'Move to…'}
        aria-haspopup="menu"
        aria-expanded={!!anchor}
        disabled={disabled}
        draggable={false}
        onClick={(e) => {
          e.stopPropagation()
          if (anchor) return setAnchor(null)
          const r = btn.current!.getBoundingClientRect()
          setAnchor({ x: r.right, y: r.bottom + 4, alignRight: true })
        }}
        onDoubleClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => e.stopPropagation()}
      >
        <Icon name="more" size={16} />
      </button>
      {anchor && (
        <Menu
          anchor={anchor}
          items={items}
          label={`Move ${n.name} to`}
          onClose={() => {
            setAnchor(null)
            btn.current?.focus()
          }}
        />
      )}
    </>
  )
}
