import type { ScriptField } from '../../api/scripts'

/** Where the action runs: the folder (or item) it was started on. */
export interface FieldContext {
  nodeId: string
  nodeName: string
}

export interface FieldProps<V> {
  field: ScriptField
  value: V | undefined
  onChange: (v: V) => void
  error: string | null
  /** The control's id (labels and errors point at it). */
  id: string
  ctx: FieldContext
  /** The step's first field takes focus when the step opens. */
  autoFocus?: boolean
}
