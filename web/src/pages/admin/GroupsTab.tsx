import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../../api/client'
import { keys } from '../../api/queries'
import type { Group } from '../../api/types'
import { ConfirmDialog } from '../../components/Dialog'
import { Icon } from '../../components/Icon'
import { PrincipalPicker } from '../../components/PrincipalPicker'
import { toast } from '../../components/Toast'
import { Avatar, Button, EmptyState, ErrorState, IconButton, Spinner, TextInput } from '../../components/ui'

export function GroupsTab() {
  const qc = useQueryClient()
  const groups = useQuery({ queryKey: keys.adminGroups, queryFn: api.adminGroups })
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [newName, setNewName] = useState('')
  const create = useMutation({
    mutationFn: (name: string) => api.adminCreateGroup(name),
    onSuccess: (g) => {
      setNewName('')
      setSelectedId(g.id)
      void qc.invalidateQueries({ queryKey: keys.adminGroups })
    },
    onError: (e) => toast(`Couldn’t create the group. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const items = groups.data?.items ?? []
  const selected = items.find((g) => g.id === selectedId) ?? items[0] ?? null

  return (
    <section className="panel groups">
      <div className="groups-list">
        <form
          className="groups-new"
          onSubmit={(e) => {
            e.preventDefault()
            if (newName.trim()) create.mutate(newName.trim())
          }}
        >
          <TextInput placeholder="New group name" value={newName} onChange={(e) => setNewName(e.target.value)} aria-label="New group name" />
          <Button type="submit" icon="plus" busy={create.isPending} disabled={!newName.trim()}>
            Create
          </Button>
        </form>
        {groups.isPending ? (
          <Spinner label="Loading groups" />
        ) : groups.isError ? (
          <ErrorState error={groups.error} onRetry={() => void groups.refetch()} />
        ) : items.length === 0 ? (
          <p className="muted groups-empty">No groups yet. Groups make it easy to share with a team, like “Design” or “435 Bourke project”.</p>
        ) : (
          <ul role="listbox" aria-label="Groups">
            {items.map((g) => (
              <li key={g.id}>
                <button type="button" role="option" aria-selected={selected?.id === g.id} className={`group-item ${selected?.id === g.id ? 'is-on' : ''}`} onClick={() => setSelectedId(g.id)}>
                  <Icon name="users" size={16} />
                  <span>{g.name}</span>
                  <span className="muted">{g.member_count}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
      <div className="groups-detail">{selected ? <GroupDetail key={selected.id} group={selected} onDeleted={() => setSelectedId(null)} /> : <EmptyState icon="users" title="Select a group" />}</div>
    </section>
  )
}

function GroupDetail({ group, onDeleted }: { group: Group; onDeleted: () => void }) {
  const qc = useQueryClient()
  const [name, setName] = useState(group.name)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const members = useQuery({ queryKey: keys.adminMembers(group.id), queryFn: () => api.adminGroupMembers(group.id) })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.adminMembers(group.id) })
    void qc.invalidateQueries({ queryKey: keys.adminGroups })
  }
  const rename = useMutation({
    mutationFn: () => api.adminRenameGroup(group.id, name.trim()),
    onSuccess: () => {
      toast('Group renamed')
      refresh()
    },
    onError: (e) => toast(`Couldn’t rename. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const del = useMutation({
    mutationFn: () => api.adminDeleteGroup(group.id),
    onSuccess: () => {
      toast(`Deleted ${group.name}`)
      void qc.invalidateQueries({ queryKey: keys.adminGroups })
      onDeleted()
    },
    onError: (e) => toast(`Couldn’t delete. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const add = useMutation({
    mutationFn: (userId: string) => api.adminAddMember(group.id, userId),
    onSuccess: refresh,
    onError: (e) => toast(`Couldn’t add. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const remove = useMutation({
    mutationFn: (userId: string) => api.adminRemoveMember(group.id, userId),
    onSuccess: refresh,
    onError: (e) => toast(`Couldn’t remove. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const memberIds = new Set((members.data?.items ?? []).map((u) => u.id))

  return (
    <div className="form-stack">
      <form
        className="group-rename"
        onSubmit={(e) => {
          e.preventDefault()
          if (name.trim() && name.trim() !== group.name) rename.mutate()
        }}
      >
        <TextInput value={name} onChange={(e) => setName(e.target.value)} aria-label="Group name" className="group-name-input" />
        <Button type="submit" disabled={!name.trim() || name.trim() === group.name} busy={rename.isPending}>
          Rename
        </Button>
        <Button variant="danger-ghost" icon="trash" onClick={() => setConfirmDelete(true)}>
          Delete group
        </Button>
      </form>
      <div>
        <h3 className="share-h">Members</h3>
        <PrincipalPicker allowGroups={false} allowAllStaff={false} excludeIds={memberIds} placeholder="Add a person" onPick={(p) => p.type === 'user' && add.mutate(p.user.id)} />
      </div>
      {members.isPending ? (
        <Spinner label="Loading members" />
      ) : members.isError ? (
        <ErrorState error={members.error} />
      ) : members.data.items.length === 0 ? (
        <p className="muted">No members yet.</p>
      ) : (
        <ul className="grants">
          {members.data.items.map((u) => (
            <li key={u.id} className="grant">
              <Avatar name={u.name} size={28} />
              <span className="principal-text">
                <span className="principal-name">{u.name}</span>
                <span className="principal-sub">{u.email}</span>
              </span>
              <IconButton icon="x" label={`Remove ${u.name}`} onClick={() => remove.mutate(u.id)} />
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={confirmDelete}
        onClose={() => setConfirmDelete(false)}
        title={`Delete “${group.name}”?`}
        confirmLabel="Delete group"
        danger
        busy={del.isPending}
        onConfirm={() => {
          setConfirmDelete(false)
          del.mutate()
        }}
      >
        <p>Everything shared with this group stops being shared with its members, unless they have access another way.</p>
      </ConfirmDialog>
    </div>
  )
}
