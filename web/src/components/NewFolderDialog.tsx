import { useState } from 'react'
import { errorMessage } from '../api/client'
import type { DriveNode } from '../api/types'
import { useNodeActions } from '../lib/actions'
import { validateName } from '../lib/format'
import { Dialog } from './Dialog'
import { Button, Field, TextInput } from './ui'

export function NewFolderDialog({ parent, onClose, onCreated }: { parent: DriveNode; onClose: () => void; onCreated: (n: DriveNode) => void }) {
  const actions = useNodeActions()
  const [name, setName] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const submit = async () => {
    const err = validateName(name)
    if (err) return setError(err)
    setBusy(true)
    try {
      const n = await actions.createFolder(parent, name.trim())
      if (n) onCreated(n)
    } catch (e) {
      setError(errorMessage(e))
      setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title="New folder"
      description={`In ${parent.name}`}
      size="s"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" busy={busy} type="submit" form="new-folder-form">
            Create folder
          </Button>
        </>
      }
    >
      <form
        id="new-folder-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <Field label="Name" error={error} htmlFor="new-folder-name">
          <TextInput
            id="new-folder-name"
            value={name}
            autoFocus
            data-autofocus
            placeholder="Untitled folder"
            onChange={(e) => {
              setName(e.target.value)
              setError(null)
            }}
          />
        </Field>
      </form>
    </Dialog>
  )
}
