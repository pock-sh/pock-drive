import { useId, useState, type ReactNode } from 'react'
import { FolderPicker } from '../../components/FolderPicker'
import { Icon } from '../../components/Icon'
import { PrincipalPicker } from '../../components/PrincipalPicker'
import { TagInput } from '../../components/Tags'
import { Avatar, Button } from '../../components/ui'
import type { FolderRef, PersonRef } from '../runFlow'
import type { FieldProps } from './types'

// The fields that pick something: people (the app's people search), a folder
// (the move/copy folder picker, starting where the action runs) and tags (the
// app's tag field, with its suggestions).

/** A labelled group for a field made of several controls. */
export function FieldGroup({ label, help, error, children, className = '' }: { label: string; help?: string; error: string | null; children: ReactNode; className?: string }) {
  const labelId = useId()
  const noteId = useId()
  return (
    <div
      role="group"
      aria-labelledby={labelId}
      aria-describedby={error || help ? noteId : undefined}
      className={`field sv-group ${error ? 'has-error' : ''} ${className}`}
    >
      <span className="field-label" id={labelId}>
        {label}
      </span>
      {children}
      {error ? (
        <div className="field-error" role="alert" id={noteId}>
          {error}
        </div>
      ) : help ? (
        <div className="field-hint" id={noteId}>
          {help}
        </div>
      ) : null}
    </div>
  )
}

export function PeopleField({ field, value, onChange, error, autoFocus }: FieldProps<PersonRef[]>) {
  const people = value ?? []
  const max = typeof field.max === 'number' ? field.max : 1
  const full = people.length >= max
  return (
    <FieldGroup label={field.label} help={field.help ?? (max > 1 ? `Up to ${max} people.` : undefined)} error={error}>
      {people.length > 0 && (
        <ul className="sv-chips" aria-label={`Chosen for ${field.label}`}>
          {people.map((p) => (
            <li key={p.id} className="chip sv-person">
              <Avatar name={p.name} size={18} />
              <span>{p.name}</span>
              <button type="button" aria-label={`Remove ${p.name}`} title="Remove" onClick={() => onChange(people.filter((x) => x.id !== p.id))}>
                <Icon name="x" size={12} />
              </button>
            </li>
          ))}
        </ul>
      )}
      {!full && (
        <PrincipalPicker
          allowGroups={false}
          allowAllStaff={false}
          excludeIds={new Set(people.map((p) => p.id))}
          placeholder={people.length ? 'Add someone else' : 'Search people by name or email'}
          autoFocus={autoFocus}
          onPick={(p) => {
            if (p.type !== 'user' || p.user.kind === 'service') return
            onChange(max === 1 ? [{ id: p.user.id, name: p.user.name }] : [...people, { id: p.user.id, name: p.user.name }])
          }}
        />
      )}
    </FieldGroup>
  )
}

export function FolderField({ field, value, onChange, error, ctx, autoFocus }: FieldProps<FolderRef | null>) {
  const [picking, setPicking] = useState(false)
  return (
    <FieldGroup label={field.label} help={field.help ?? `A folder inside “${ctx.nodeName}”.`} error={error}>
      <div className="sv-folder">
        {value ? (
          <span className="sv-folder-chosen">
            <Icon name="folder" size={16} />
            <span>{value.name}</span>
          </span>
        ) : (
          <span className="muted">No folder chosen.</span>
        )}
        <Button size="s" icon="folder" onClick={() => setPicking(true)} data-autofocus={autoFocus || undefined}>
          {value ? 'Change…' : 'Choose…'}
        </Button>
        {value && !field.required && (
          <Button size="s" variant="ghost" onClick={() => onChange(null)}>
            Clear
          </Button>
        )}
      </div>
      {picking && (
        <FolderPicker
          title={field.label}
          confirmLabel="Choose this folder"
          startId={ctx.nodeId}
          requireUpload={false}
          note="The action checks that the folder is one it may use."
          onClose={() => setPicking(false)}
          onPick={(f) => {
            setPicking(false)
            onChange({ id: f.id, name: f.name })
          }}
        />
      )}
    </FieldGroup>
  )
}

export function TagsField({ field, value, onChange, error, ctx, autoFocus }: FieldProps<string[]>) {
  const tags = value ?? []
  const max = typeof field.max === 'number' ? field.max : 20
  const help = field.help ?? (field.prefix ? `Tags starting with ${field.prefix}.` : undefined)
  return (
    <FieldGroup label={field.label} help={help} error={error}>
      {tags.length > 0 && (
        <ul className="sv-chips" aria-label={`Tags for ${field.label}`}>
          {tags.map((t) => (
            <li key={t} className="chip">
              <span>{t}</span>
              <button type="button" aria-label={`Remove tag ${t}`} title="Remove" onClick={() => onChange(tags.filter((x) => x !== t))}>
                <Icon name="x" size={12} />
              </button>
            </li>
          ))}
        </ul>
      )}
      {tags.length < max && (
        <TagInput
          label={`Add a tag to ${field.label}`}
          folderId={ctx.nodeId}
          exclude={tags}
          autoFocus={autoFocus}
          onAdd={(t) => {
            if (!tags.includes(t)) onChange([...tags, t])
          }}
        />
      )}
    </FieldGroup>
  )
}
