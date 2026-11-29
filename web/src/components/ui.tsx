import { cloneElement, forwardRef, isValidElement, useId, type AriaAttributes, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactNode, type SelectHTMLAttributes } from 'react'
import { errorMessage } from '../api/client'
import { initials } from '../lib/format'
import { Icon, type IconName } from './Icon'

type Variant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'danger-ghost'

export const Button = forwardRef<
  HTMLButtonElement,
  ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; icon?: IconName; size?: 'm' | 's'; busy?: boolean }
>(function Button({ variant = 'secondary', icon, size = 'm', busy, children, className = '', disabled, type = 'button', ...rest }, ref) {
  return (
    <button
      ref={ref}
      type={type}
      className={`btn btn-${variant} btn-${size} ${className}`}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      {...rest}
    >
      {busy ? <Spinner size={14} /> : icon ? <Icon name={icon} size={size === 's' ? 15 : 17} /> : null}
      {children && <span>{children}</span>}
    </button>
  )
})

export const IconButton = forwardRef<
  HTMLButtonElement,
  ButtonHTMLAttributes<HTMLButtonElement> & { icon: IconName; label: string; pressed?: boolean; size?: number }
>(function IconButton({ icon, label, pressed, size = 18, className = '', type = 'button', ...rest }, ref) {
  return (
    <button
      ref={ref}
      type={type}
      className={`icon-btn ${pressed ? 'is-pressed' : ''} ${className}`}
      aria-label={label}
      title={label}
      aria-pressed={pressed}
      {...rest}
    >
      <Icon name={icon} size={size} />
    </button>
  )
})

export function Spinner({ size = 16, label }: { size?: number; label?: string }) {
  return (
    <span className="spinner" style={{ width: size, height: size }} role={label ? 'status' : undefined} aria-label={label}>
      <svg viewBox="0 0 24 24" width={size} height={size} aria-hidden="true">
        <circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" strokeOpacity="0.2" strokeWidth="2.5" />
        <path d="M21 12a9 9 0 0 0-9-9" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" />
      </svg>
    </span>
  )
}

export function Switch({
  checked,
  onChange,
  label,
  disabled,
  description,
  hideLabel,
}: {
  checked: boolean
  onChange: (v: boolean) => void
  label: string
  disabled?: boolean
  description?: ReactNode
  hideLabel?: boolean
}) {
  const id = useId()
  return (
    <span className={`switch-row ${disabled ? 'is-disabled' : ''}`}>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        aria-label={hideLabel ? label : undefined}
        className="switch"
        disabled={disabled}
        onClick={() => onChange(!checked)}
      >
        <span className="switch-knob" />
      </button>
      {!hideLabel && (
        <label htmlFor={id} className="switch-label">
          <span>{label}</span>
          {description && <span className="switch-desc">{description}</span>}
        </label>
      )}
    </span>
  )
}

export function Segmented<T extends string>({
  value,
  options,
  onChange,
  label,
}: {
  value: T
  options: { value: T; label: string; icon?: IconName; disabled?: boolean; title?: string }[]
  onChange: (v: T) => void
  label: string
}) {
  return (
    <div className="segmented" role="radiogroup" aria-label={label}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={value === o.value}
          disabled={o.disabled}
          title={o.title ?? o.label}
          className={value === o.value ? 'is-on' : ''}
          onClick={() => onChange(o.value)}
        >
          {o.icon && <Icon name={o.icon} size={16} />}
          <span className={o.icon ? 'sr-only-narrow' : ''}>{o.label}</span>
        </button>
      ))}
    </div>
  )
}

export function Avatar({ name, size = 26 }: { name: string | null | undefined; size?: number }) {
  // Stable hue from the name so people are recognisable at a glance.
  let h = 0
  for (const c of name ?? '') h = (h * 31 + c.charCodeAt(0)) % 360
  return (
    <span className="avatar" style={{ width: size, height: size, fontSize: size * 0.4, ['--h' as string]: h }} aria-hidden="true">
      {initials(name)}
    </span>
  )
}

export function Badge({ children, tone = 'neutral', icon, title }: { children: ReactNode; tone?: 'neutral' | 'accent' | 'warn' | 'danger'; icon?: IconName; title?: string }) {
  return (
    <span className={`badge badge-${tone}`} title={title}>
      {icon && <Icon name={icon} size={12} strokeWidth={2} />}
      {children}
    </span>
  )
}

export function Kbd({ children }: { children: ReactNode }) {
  return <kbd className="kbd">{children}</kbd>
}

export function EmptyState({ icon = 'folder', title, children, action }: { icon?: IconName; title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <div className="empty-mark">
        <Icon name={icon} size={28} strokeWidth={1.4} />
      </div>
      <h2 className="empty-title">{title}</h2>
      {children && <div className="empty-body">{children}</div>}
      {action && <div className="empty-action">{action}</div>}
    </div>
  )
}

export function ErrorState({ error, onRetry, title = 'This didn’t load' }: { error: unknown; onRetry?: () => void; title?: string }) {
  return (
    <div className="empty empty-error" role="alert">
      <div className="empty-mark">
        <Icon name="alert" size={26} strokeWidth={1.5} />
      </div>
      <h2 className="empty-title">{title}</h2>
      <div className="empty-body">{errorMessage(error)}</div>
      {onRetry && (
        <div className="empty-action">
          <Button icon="refresh" onClick={onRetry}>
            Try again
          </Button>
        </div>
      )}
    </div>
  )
}

export function Field({ label, hint, error, children, htmlFor }: { label: string; hint?: ReactNode; error?: string | null; children: ReactNode; htmlFor?: string }) {
  const noteId = useId()
  const note = error || hint ? noteId : undefined
  return (
    <div className={`field ${error ? 'has-error' : ''}`}>
      <label className="field-label" htmlFor={htmlFor}>
        {label}
      </label>
      {describeControl(children, note, !!error)}
      {error ? (
        <div className="field-error" role="alert" id={noteId}>
          {error}
        </div>
      ) : hint ? (
        <div className="field-hint" id={noteId}>
          {hint}
        </div>
      ) : null}
    </div>
  )
}

// A Field holding one control ties it to the error or hint shown under it
// (aria-describedby) and marks it invalid with the error. Other children,
// such as a group of radios, are left as they are.
function describeControl(children: ReactNode, note: string | undefined, invalid: boolean): ReactNode {
  if (!isValidElement<{ 'aria-describedby'?: string; 'aria-invalid'?: AriaAttributes['aria-invalid'] }>(children)) return children
  const t = children.type
  if (t !== 'input' && t !== 'select' && t !== 'textarea' && t !== TextInput && t !== Select) return children
  const own = children.props['aria-describedby']
  return cloneElement(children, {
    'aria-describedby': [own, note].filter(Boolean).join(' ') || undefined,
    'aria-invalid': invalid || children.props['aria-invalid'] || undefined,
  })
}

export const TextInput = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement>>(function TextInput({ className = '', ...rest }, ref) {
  return <input ref={ref} className={`input ${className}`} {...rest} />
})

export function Select({ className = '', children, ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <span className={`select ${className}`}>
      <select {...rest}>{children}</select>
      <Icon name="chevron-down" size={14} />
    </span>
  )
}

export function Skeleton({ width = '100%', height = 12 }: { width?: number | string; height?: number }) {
  return <span className="skeleton" style={{ width, height }} aria-hidden="true" />
}

export function isMac() {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
}

export const MOD = isMac() ? '⌘' : 'Ctrl'
export const ALT = isMac() ? '⌥' : 'Alt'
