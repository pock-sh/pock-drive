import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { dismissAll, toast, Toaster } from './Toast'

describe('toast timing', () => {
  afterEach(() => {
    act(() => dismissAll())
    vi.useRealTimers()
  })

  it('waits while the pointer is on the toasts, then runs out after leaving', () => {
    vi.useFakeTimers()
    render(<Toaster />)
    act(() => {
      toast('Pinned “Briefings” to the sidebar', { action: { label: 'Undo', onClick: () => {} } })
    })
    const region = screen.getByRole('region', { name: 'Messages' })
    act(() => vi.advanceTimersByTime(5000))
    fireEvent.pointerEnter(region)
    act(() => vi.advanceTimersByTime(60_000))
    expect(screen.getByText('Pinned “Briefings” to the sidebar')).toBeTruthy()
    fireEvent.pointerLeave(region)
    act(() => vi.advanceTimersByTime(1000))
    expect(screen.getByText('Pinned “Briefings” to the sidebar')).toBeTruthy() // 2 s were left
    act(() => vi.advanceTimersByTime(1100))
    expect(screen.queryByText('Pinned “Briefings” to the sidebar')).toBeNull()
  })

  it('waits while keyboard focus is on Undo, and a click on it lets later toasts run out', () => {
    vi.useFakeTimers()
    render(<Toaster />)
    const undo = vi.fn()
    act(() => {
      toast('Unpinned “Briefings”', { action: { label: 'Undo', onClick: undo } })
    })
    const button = screen.getByRole('button', { name: 'Undo' })
    fireEvent.focus(button)
    act(() => vi.advanceTimersByTime(30_000))
    fireEvent.click(button)
    expect(undo).toHaveBeenCalled()
    act(() => {
      toast('Saved')
    })
    act(() => vi.advanceTimersByTime(4100))
    expect(screen.queryByText('Saved')).toBeNull()
  })
})
