import type { ReactNode } from 'react'
import type { ScriptField } from '../../api/scripts'
import { Field, Select, TextInput } from '../../components/ui'
import { resolveDate } from '../runFlow'
import type { FieldProps } from './types'

// The plain field types: text, textarea, number, select, checkbox, date. Each
// is the app's own control inside the app's Field (label, hint, error tied to
// the control for screen readers).

export function TextField({ field, value, onChange, error, id, autoFocus }: FieldProps<string>) {
  return (
    <Field label={field.label} hint={field.help} error={error} htmlFor={id}>
      <TextInput
        id={id}
        type={field.secret ? 'password' : 'text'}
        value={value ?? ''}
        onChange={(e) => onChange(e.target.value)}
        maxLength={field.max_length ?? 200}
        placeholder={field.placeholder}
        required={field.required}
        autoComplete={field.secret ? 'off' : undefined}
        data-autofocus={autoFocus || undefined}
      />
    </Field>
  )
}

export function TextareaField({ field, value, onChange, error, id, autoFocus }: FieldProps<string>) {
  const max = field.max_length ?? 2000
  const n = [...(value ?? '')].length
  return (
    <Field label={field.label} hint={hintWithCount(field.help, n, max)} error={error} htmlFor={id}>
      <textarea
        id={id}
        className="input sv-textarea"
        value={value ?? ''}
        onChange={(e) => onChange(e.target.value)}
        maxLength={max}
        rows={4}
        placeholder={field.placeholder}
        required={field.required}
        data-autofocus={autoFocus || undefined}
      />
    </Field>
  )
}

function hintWithCount(help: string | undefined, n: number, max: number): ReactNode {
  // The count only once it matters, so a short note stays quiet.
  if (n < max * 0.8) return help
  return (
    <>
      {help ? `${help} ` : ''}
      <span className="sv-count">
        {n} of {max}
      </span>
    </>
  )
}

export function NumberField({ field, value, onChange, error, id, autoFocus }: FieldProps<string>) {
  return (
    <Field label={field.label} hint={field.help ?? rangeHint(field)} error={error} htmlFor={id}>
      <TextInput
        id={id}
        type="number"
        inputMode={field.integer ? 'numeric' : 'decimal'}
        value={value ?? ''}
        onChange={(e) => onChange(e.target.value)}
        min={typeof field.min === 'number' ? field.min : undefined}
        max={typeof field.max === 'number' ? field.max : undefined}
        step={field.step ?? (field.integer ? 1 : 'any')}
        placeholder={field.placeholder}
        required={field.required}
        className="sv-number"
        data-autofocus={autoFocus || undefined}
      />
    </Field>
  )
}

function rangeHint(f: ScriptField): string | undefined {
  const min = typeof f.min === 'number' ? f.min : undefined
  const max = typeof f.max === 'number' ? f.max : undefined
  if (min !== undefined && max !== undefined) return `From ${min} to ${max}.`
  if (min !== undefined) return `${min} or more.`
  if (max !== undefined) return `Up to ${max}.`
  return undefined
}

export function SelectField({ field, value, onChange, error, id, autoFocus }: FieldProps<string>) {
  const options = field.options ?? []
  return (
    <Field label={field.label} hint={field.help} error={error} htmlFor={id}>
      <Select id={id} value={value ?? ''} onChange={(e) => onChange(e.target.value)} required={field.required} data-autofocus={autoFocus || undefined}>
        {(!value || !field.required) && <option value="">{field.required ? 'Choose…' : 'None'}</option>}
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </Select>
    </Field>
  )
}

export function CheckboxField({ field, value, onChange, error, id, autoFocus }: FieldProps<boolean>) {
  const note = `${id}-note`
  return (
    <div className={`field sv-check ${error ? 'has-error' : ''}`}>
      <label className="sv-check-row" htmlFor={id}>
        <input
          id={id}
          type="checkbox"
          checked={value === true}
          onChange={(e) => onChange(e.target.checked)}
          aria-describedby={error || field.help ? note : undefined}
          aria-invalid={error ? true : undefined}
          data-autofocus={autoFocus || undefined}
        />
        <span>{field.label}</span>
      </label>
      {error ? (
        <div className="field-error" role="alert" id={note}>
          {error}
        </div>
      ) : field.help ? (
        <div className="field-hint" id={note}>
          {field.help}
        </div>
      ) : null}
    </div>
  )
}

export function DateField({ field, value, onChange, error, id, autoFocus }: FieldProps<string>) {
  return (
    <Field label={field.label} hint={field.help} error={error} htmlFor={id}>
      <TextInput
        id={id}
        type="date"
        value={value ?? ''}
        onChange={(e) => onChange(e.target.value)}
        min={resolveDate(field.min)}
        max={resolveDate(field.max)}
        required={field.required}
        className="sv-date"
        data-autofocus={autoFocus || undefined}
      />
    </Field>
  )
}
