import { afterEach, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { PrincipalPicker } from './PrincipalPicker'

afterEach(() => {
  vi.useRealTimers()
})

// A timer that outlives the picker fires into React after the page (in
// tests, jsdom) is gone: vitest then fails the run with "window is not
// defined" after every test has passed. Leaving the field closes its list a
// moment later; unmounting must cancel that.
it('leaves no timer behind once unmounted, even just after a blur', () => {
  vi.useFakeTimers()
  const qc = new QueryClient()
  const { unmount } = render(
    <QueryClientProvider client={qc}>
      <PrincipalPicker onPick={() => {}} />
    </QueryClientProvider>,
  )
  const input = screen.getByRole('combobox')
  fireEvent.focus(input)
  fireEvent.change(input, { target: { value: 'pep' } })
  fireEvent.blur(input)
  unmount()
  qc.clear()
  act(() => {
    vi.advanceTimersByTime(0) // the query cache's batched notifications
  })
  expect(vi.getTimerCount()).toBe(0)
})

it('still closes the list a moment after the field loses focus', () => {
  vi.useFakeTimers()
  const qc = new QueryClient()
  render(
    <QueryClientProvider client={qc}>
      <PrincipalPicker onPick={() => {}} />
    </QueryClientProvider>,
  )
  const input = screen.getByRole('combobox')
  fireEvent.focus(input)
  expect(input.getAttribute('aria-expanded')).toBe('true')
  fireEvent.blur(input)
  expect(input.getAttribute('aria-expanded')).toBe('true')
  act(() => {
    vi.advanceTimersByTime(200)
  })
  expect(input.getAttribute('aria-expanded')).toBe('false')
  // Back in before the list closes: it stays open.
  fireEvent.focus(input)
  fireEvent.blur(input)
  fireEvent.focus(input)
  act(() => {
    vi.advanceTimersByTime(200)
  })
  expect(input.getAttribute('aria-expanded')).toBe('true')
  qc.clear()
})
