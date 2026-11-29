import { describe, expect, it } from 'vitest'
import type { StepWhen } from '../api/scripts'
import vectors from './when_vectors.json'
import { activeSteps } from './when'

type Case = { name: string; steps: { fields: string[]; when: StepWhen | null }[]; values: Record<string, unknown>; active: number[] }

describe('wizard steps that apply (when_vectors.json)', () => {
  for (const c of vectors.cases as Case[]) {
    it(c.name, () => {
      const steps = c.steps.map((s) => ({ when: s.when, fields: s.fields.map((name) => ({ name, type: 'text' as const, label: name })) }))
      expect(activeSteps(steps, c.values)).toEqual(c.active)
    })
  }
})
