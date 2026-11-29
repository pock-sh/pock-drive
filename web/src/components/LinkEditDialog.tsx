import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import type { Link, LinkMode, LinkPatch } from '../api/types'
import { endOfDayIso } from '../lib/format'
import { copyText } from '../lib/keys'
import { dateInputValue, linkAddress, slugError, slugify } from '../lib/links'
import { cleanMessage, messageIsEmpty } from '../lib/richText'
import { Dialog } from './Dialog'
import { Icon } from './Icon'
import { MessageEditor } from './MessageEditor'
import { toast } from './Toast'
import { Button, Field, Segmented, TextInput } from './ui'

/** The readable address input: drive.pock.example/s/[ your-slug ]. */
export function SlugInput({ id, value, onChange, autoFocus, name }: { id: string; value: string; onChange: (v: string) => void; autoFocus?: boolean; name?: string }) {
  // The example is the item's own name as an address, not someone else's project.
  const example = slugExample(name)
  return (
    <div className="slug-input">
      <span className="slug-prefix" aria-hidden="true">
        {window.location.host}/s/
      </span>
      <TextInput
        id={id}
        value={value}
        autoFocus={autoFocus}
        autoComplete="off"
        spellCheck={false}
        placeholder={example}
        onChange={(e) => onChange(slugify(e.target.value))}
        // Tidy the ends once they're done typing.
        onBlur={() => onChange(value.replace(/^-+|-+$/g, ''))}
      />
    </div>
  )
}

/** "Avengers Tower – structural.pdf" → "avengers-tower-structural"; a short generic one without a name. */
export function slugExample(name?: string | null): string {
  const base = (name ?? '').replace(/\.[a-z0-9]{1,8}$/i, '')
  const s = slugify(base).replace(/^-+|-+$/g, '').slice(0, 31).replace(/-+$/, '')
  return s.length >= 3 ? s : 'project-name'
}

type PwAction = 'keep' | 'set' | 'remove'

/** Edit a live link in place: address, access, message, password, expiry, use limit. */
export function LinkEditDialog({ link, onClose, onSaved }: { link: Link; onClose: () => void; onSaved?: (l: Link) => void }) {
  const qc = useQueryClient()
  const upload = link.mode === 'upload'
  const [slug, setSlug] = useState(link.slug ?? '')
  const [mode, setMode] = useState<LinkMode>(link.mode)
  const [pwAction, setPwAction] = useState<PwAction>(link.has_password ? 'keep' : 'remove')
  const [password, setPassword] = useState('')
  const [expires, setExpires] = useState(dateInputValue(link.expires_at))
  const [maxUses, setMaxUses] = useState(link.max_uses !== null ? String(link.max_uses) : '')
  const [message, setMessage] = useState(link.message ?? '')
  const [label, setLabel] = useState(link.label ?? '')

  const patch = (): LinkPatch => {
    const p: LinkPatch = {}
    if (slug !== (link.slug ?? '')) p.slug = slug
    if (mode !== link.mode) p.mode = mode
    const now = messageIsEmpty(message) ? '' : cleanMessage(message)
    if (now !== (messageIsEmpty(link.message) ? '' : cleanMessage(link.message ?? ''))) p.message = now
    if (label.trim() !== (link.label ?? '')) p.label = label.trim()
    if (pwAction === 'set' && password) p.password = password
    if (pwAction === 'remove' && link.has_password) p.password = ''
    if (expires !== dateInputValue(link.expires_at)) {
      if (expires) p.expires_at = endOfDayIso(expires)
      else p.clear_expiry = true
    }
    const had = link.max_uses !== null ? String(link.max_uses) : ''
    if (maxUses !== had) {
      if (maxUses) p.max_uses = Number(maxUses)
      else p.clear_max_uses = true
    }
    return p
  }
  const changes = patch()
  const dirty = Object.keys(changes).length > 0
  const slugProblem = slugError(slug)
  const pwMissing = pwAction === 'set' && !password

  const m = useMutation({
    mutationFn: () => api.updateLink(link.id, changes),
    onSuccess: (l) => {
      void qc.invalidateQueries({ queryKey: ['links'] })
      void qc.invalidateQueries({ queryKey: ['share-activity'] })
      if (changes.slug !== undefined && l.url) {
        void copyText(l.url)
        toast(l.slug ? `Link saved. New address ${linkAddress(l)} copied.` : 'Link saved. It uses its random address again.')
      } else {
        toast(changes.password !== undefined ? 'Link saved. Anyone who unlocked it needs the new password.' : 'Link saved')
      }
      onSaved?.(l)
      onClose()
    },
  })

  const today = new Date().toISOString().slice(0, 10)
  return (
    <Dialog
      open
      onClose={onClose}
      title="Edit share link"
      description={link.node_name ? `For “${link.node_name}”. Changes apply straight away.` : 'Changes apply straight away.'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" busy={m.isPending} disabled={!dirty || !!slugProblem || pwMissing} onClick={() => m.mutate()}>
            Save
          </Button>
        </>
      }
    >
      <form
        className="link-edit"
        onSubmit={(e) => {
          e.preventDefault()
          if (dirty && !slugProblem && !pwMissing) m.mutate()
        }}
      >
        <Field
          label="Address"
          htmlFor="le-slug"
          error={slugProblem}
          hint={slug ? 'The random address keeps working too.' : 'Optional. Leave empty to use only the random address.'}
        >
          <SlugInput id="le-slug" value={slug} onChange={setSlug} autoFocus name={link.node_name} />
        </Field>
        {link.slug && slug !== link.slug && (
          <p className="field-hint warn-text">
            <Icon name="alert" size={14} /> /s/{link.slug} will stop working.
          </p>
        )}

        {!upload && (
          <Segmented
            label="What the link allows"
            value={mode}
            onChange={setMode}
            options={[
              { value: 'view', label: 'View only' },
              { value: 'download', label: 'View and download' },
            ]}
          />
        )}

        <Field label="Who is it for?" hint="Optional. Only you and your colleagues see it." htmlFor="le-label">
          <TextInput id="le-label" maxLength={120} value={label} onChange={(e) => setLabel(e.target.value)} />
        </Field>
        <Field label="Message" hint="Optional. Shown at the top of the link’s page." htmlFor="le-message">
          <MessageEditor id="le-message" label="Message" value={message} onChange={setMessage} placeholder={upload ? 'What to send, and anything they should know.' : 'A note for whoever opens the link.'} />
        </Field>

        <fieldset className="link-edit-pw">
          <legend>Password</legend>
          {link.has_password ? (
            <Segmented
              label="Password"
              value={pwAction}
              onChange={(v) => {
                setPwAction(v)
                setPassword('')
              }}
              options={[
                { value: 'keep', label: 'Keep it' },
                { value: 'set', label: 'Change it' },
                { value: 'remove', label: 'Remove it' },
              ]}
            />
          ) : (
            <Segmented
              label="Password"
              value={pwAction === 'set' ? 'set' : 'remove'}
              onChange={(v) => {
                setPwAction(v)
                setPassword('')
              }}
              options={[
                { value: 'remove', label: 'No password' },
                { value: 'set', label: 'Add a password' },
              ]}
            />
          )}
          {pwAction === 'set' && (
            <TextInput type="password" autoComplete="new-password" aria-label="New password" placeholder="New password" value={password} onChange={(e) => setPassword(e.target.value)} />
          )}
          <p className="field-hint">
            {pwAction === 'set'
              ? 'Everyone, including people who already unlocked it, will need the new password. Send it separately.'
              : pwAction === 'remove'
                ? link.has_password
                  ? 'Anyone with the link can open it.'
                  : 'Anyone with the link can open it. Signed-in people who can open the folder never need one.'
                : 'Signed-in people who can open the folder skip it.'}
          </p>
        </fieldset>

        <div className="link-form-grid">
          <Field label="Expires" hint={expires ? 'At the end of that day' : 'Never'} htmlFor="le-exp">
            <div className="input-with-clear">
              <TextInput id="le-exp" type="date" min={today} value={expires} onChange={(e) => setExpires(e.target.value)} />
              {expires && (
                <button type="button" className="link-btn" onClick={() => setExpires('')}>
                  No expiry
                </button>
              )}
            </div>
          </Field>
          <Field label={upload ? 'Max uploads' : 'Max uses'} hint={`${link.uses} so far${maxUses ? '' : ', no limit'}`} htmlFor="le-max">
            <TextInput id="le-max" type="number" min={1} step={1} inputMode="numeric" value={maxUses} onChange={(e) => setMaxUses(e.target.value)} placeholder="No limit" />
          </Field>
        </div>
        {m.isError && <p className="form-error">{errorMessage(m.error)}</p>}
      </form>
    </Dialog>
  )
}
