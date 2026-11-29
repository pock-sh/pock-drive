import type { ComponentType } from 'react'
import type { FieldType, ScriptField } from '../../api/scripts'
import { fieldType, type UiValue } from '../runFlow'
import { AddressField } from './AddressField'
import { CheckboxField, DateField, NumberField, SelectField, TextareaField, TextField } from './basic'
import { FolderField, PeopleField, TagsField } from './pickers'
import type { FieldContext, FieldProps } from './types'

export type { FieldContext } from './types'

// One component per field type (spec §7.2). A new type is one line here and
// one component.

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const REGISTRY: Record<FieldType, ComponentType<FieldProps<any>>> = {
  text: TextField,
  textarea: TextareaField,
  number: NumberField,
  select: SelectField,
  checkbox: CheckboxField,
  date: DateField,
  people: PeopleField,
  folder: FolderField,
  address: AddressField,
  tags: TagsField,
}

export function ScriptFieldInput({
  field,
  value,
  onChange,
  error,
  id,
  ctx,
  autoFocus,
}: {
  field: ScriptField
  value: UiValue
  onChange: (v: UiValue) => void
  error: string | null
  id: string
  ctx: FieldContext
  autoFocus?: boolean
}) {
  const C = REGISTRY[fieldType(field)] ?? TextField
  return <C field={field} value={value} onChange={onChange} error={error} id={id} ctx={ctx} autoFocus={autoFocus} />
}
