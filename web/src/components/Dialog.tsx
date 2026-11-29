import { useId, useLayoutEffect, useRef, type ReactNode } from 'react'
import { openModal } from '../lib/modals'
import { IconButton } from './ui'

// Native <dialog> in the top layer: focus trap, Escape and inertness for free.
export function Dialog({
  open,
  onClose,
  title,
  description,
  children,
  footer,
  size = 'm',
  className = '',
  bodyOnErrorCapture,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  footer?: ReactNode
  size?: 's' | 'm' | 'l'
  className?: string
  /** Capture phase error handler on the body, for media that fails to load inside it. */
  bodyOnErrorCapture?: () => void
}) {
  if (!open) return null
  return (
    <DialogInner onClose={onClose} title={title} description={description} footer={footer} size={size} className={className} bodyOnErrorCapture={bodyOnErrorCapture}>
      {children}
    </DialogInner>
  )
}

function DialogInner({
  onClose,
  title,
  description,
  children,
  footer,
  size,
  className,
  bodyOnErrorCapture,
}: {
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  footer?: ReactNode
  size: 's' | 'm' | 'l'
  className: string
  bodyOnErrorCapture?: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  useLayoutEffect(() => {
    const d = ref.current
    if (!d) return
    const previouslyFocused = document.activeElement as HTMLElement | null
    const close = openModal(d)
    const autofocus = d.querySelector<HTMLElement>('[autofocus], [data-autofocus]')
    autofocus?.focus()
    return () => {
      close()
      previouslyFocused?.focus?.()
    }
  }, [])

  return (
    <dialog
      ref={ref}
      className={`dialog dialog-${size} ${className}`}
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault()
        closeRef.current()
      }}
      onMouseDown={(e) => {
        // click on the backdrop (the dialog element itself, outside the panel)
        if (e.target === ref.current) closeRef.current()
      }}
      onKeyDown={(e) => e.stopPropagation()}
    >
      <div className="dialog-panel">
        <header className="dialog-head">
          <div>
            <h2 id={titleId} className="dialog-title">
              {title}
            </h2>
            {description && <p className="dialog-desc">{description}</p>}
          </div>
          <IconButton icon="x" label="Close" onClick={() => closeRef.current()} />
        </header>
        <div className="dialog-body" onErrorCapture={bodyOnErrorCapture}>
          {children}
        </div>
        {footer && <footer className="dialog-foot">{footer}</footer>}
      </div>
    </dialog>
  )
}

export function ConfirmDialog({
  open,
  onClose,
  onConfirm,
  title,
  children,
  confirmLabel,
  danger,
  busy,
  confirmDisabled,
}: {
  open: boolean
  onClose: () => void
  onConfirm: () => void
  title: string
  children?: ReactNode
  confirmLabel: string
  danger?: boolean
  busy?: boolean
  /** Keeps the confirm button off until the dialog's own fields are valid. */
  confirmDisabled?: boolean
}) {
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={title}
      size="s"
      footer={
        <>
          <button type="button" className="btn btn-ghost btn-m" onClick={onClose}>
            <span>Cancel</span>
          </button>
          <button type="button" className={`btn btn-m ${danger ? 'btn-danger' : 'btn-primary'}`} onClick={onConfirm} disabled={busy || confirmDisabled} data-autofocus>
            <span>{confirmLabel}</span>
          </button>
        </>
      }
    >
      {children}
    </Dialog>
  )
}
