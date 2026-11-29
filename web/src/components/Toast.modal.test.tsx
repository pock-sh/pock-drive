import { afterEach, describe, expect, it } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { Dialog } from './Dialog'
import { dismissAll, toast, Toaster } from './Toast'

// A modal <dialog> sits in the top layer and makes the page inert, so a toast
// raised while one is open must render inside it to be seen and clicked.

function Page() {
  const [open, setOpen] = useState(false)
  const [nested, setNested] = useState(false)
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        open
      </button>
      <Dialog open={open} onClose={() => setOpen(false)} title="Share">
        <button type="button" onClick={() => setNested(true)}>
          nested
        </button>
        <button type="button" onClick={() => setOpen(false)}>
          close outer
        </button>
      </Dialog>
      <Dialog open={nested} onClose={() => setNested(false)} title="Also notify">
        <button type="button" onClick={() => setNested(false)}>
          close inner
        </button>
      </Dialog>
      <Toaster />
    </>
  )
}

describe('toasts over modal dialogs', () => {
  afterEach(() => act(() => dismissAll()))

  it('render inside the top open dialog, as the one region, and return to the page when it closes', () => {
    render(<Page />)
    fireEvent.click(screen.getByText('open'))
    let undone = 0
    act(() => {
      toast('Ben will be told', { action: { label: 'Undo', onClick: () => undone++ } })
    })
    const outer = screen.getByRole('dialog', { name: 'Share' })
    expect(screen.getAllByRole('region', { name: 'Messages' })).toHaveLength(1)
    expect(outer.contains(screen.getByText('Ben will be told'))).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(undone).toBe(1)

    // A dialog over the dialog: the region follows the top one.
    fireEvent.click(screen.getByText('nested'))
    act(() => {
      toast('Second')
    })
    const inner = screen.getByRole('dialog', { name: 'Also notify' })
    expect(inner.contains(screen.getByText('Second'))).toBe(true)
    expect(screen.getAllByRole('region', { name: 'Messages' })).toHaveLength(1)
    fireEvent.click(screen.getByText('close inner'))
    expect(outer.contains(screen.getByText('Second'))).toBe(true)
    fireEvent.click(screen.getByText('close outer'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByText('Second').closest('dialog')).toBeNull()
    expect(screen.getAllByRole('region', { name: 'Messages' })).toHaveLength(1)
  })
})
