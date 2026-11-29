import type { ScriptStep, StepWhen } from '../api/scripts'

// Which wizard steps apply (spec S-20). The server decides
// (scriptdecl.ValidateAction); this is the browser's copy of the same rule so
// the wizard can show the right steps before it asks. The vectors in
// when_vectors.json pin the rule down; the Go side should read the same file.
//
// The rule:
//  - a step with no `when` always applies;
//  - `is`: the field's value equals it; `is_not`: it doesn't (a missing value
//    is "not" anything); `any_of`: equals one of them; `checked`: a checkbox
//    is ticked (true) or not (false; a missing value is not ticked);
//  - a value from a step that does not apply counts as missing, so steps are
//    worked out in order and a later step can't be switched on by an answer
//    the person can no longer see.

export type WireValues = Record<string, unknown>

function same(a: unknown, b: unknown): boolean {
  if (a === undefined || a === null) return false
  // Selects send strings; a declaration may write `is = 3` for "3".
  return a === b || String(a) === String(b)
}

export function whenHolds(when: StepWhen | null | undefined, values: WireValues): boolean {
  if (!when) return true
  const v = values[when.field]
  if (when.checked !== undefined) return when.checked ? v === true : v !== true
  if (when.is !== undefined) return same(v, when.is)
  if (when.is_not !== undefined) return !same(v, when.is_not)
  if (when.any_of !== undefined) return when.any_of.some((x) => same(v, x))
  return true
}

/** The indexes of the steps that apply, given the answers so far. */
export function activeSteps(steps: readonly Pick<ScriptStep, 'when' | 'fields'>[], values: WireValues): number[] {
  const seen: WireValues = {}
  const out: number[] = []
  steps.forEach((s, i) => {
    if (!whenHolds(s.when, seen)) return
    out.push(i)
    for (const f of s.fields) if (f.name in values) seen[f.name] = values[f.name]
  })
  return out
}
