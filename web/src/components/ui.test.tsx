import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { Field, Select, TextInput } from './ui'

const description = (el: HTMLElement) =>
  (el.getAttribute('aria-describedby') ?? '')
    .split(' ')
    .map((id) => document.getElementById(id)?.textContent ?? '')
    .join(' ')
    .trim()

describe('Field', () => {
  it('ties its control to the error, and marks it invalid', () => {
    render(
      <Field label="Name" htmlFor="n" error="Give it a name">
        <TextInput id="n" />
      </Field>,
    )
    const input = screen.getByLabelText('Name')
    expect(input.getAttribute('aria-invalid')).toBe('true')
    expect(description(input)).toBe('Give it a name')
  })

  it('describes the control with its hint when there is no error', () => {
    render(
      <Field label="Kind" htmlFor="k" hint="What it holds">
        <Select id="k" aria-describedby="other">
          <option>One</option>
        </Select>
      </Field>,
    )
    const select = screen.getByLabelText('Kind')
    expect(select.hasAttribute('aria-invalid')).toBe(false)
    expect(select.getAttribute('aria-describedby')?.split(' ')).toContain('other')
    expect(description(select)).toBe('What it holds')
  })

  it('leaves children that are not one control alone', () => {
    render(
      <Field label="Pick" error="Pick one">
        <div data-testid="group">
          <input type="radio" />
        </div>
      </Field>,
    )
    expect(screen.getByTestId('group').hasAttribute('aria-invalid')).toBe(false)
  })
})
