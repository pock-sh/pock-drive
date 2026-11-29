import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { VideoControls } from './VideoControls'

function setup() {
  const onSeek = vi.fn()
  const outerKey = vi.fn()
  render(<div onKeyDown={outerKey}>
    <VideoControls name="Walkthrough" large ready playing={false} waiting={false} time={12} duration={100}
      hasAudio muted={false} volume={1} loop={false} onLoop={vi.fn()} onToggle={vi.fn()} onSeek={onSeek} onVolume={vi.fn()}>
      <video />
    </VideoControls>
  </div>)
  return { onSeek, outerKey }
}

describe('video review controls', () => {
  it('jumps to a fractional time, rejects invalid input and restores keyboard focus', () => {
    const { onSeek } = setup()
    fireEvent.click(screen.getByRole('button', { name: /Go to time/ }))
    const field = screen.getByRole('textbox')
    fireEvent.change(field, { target: { value: '1:71' } })
    fireEvent.submit(field.closest('form')!)
    expect(onSeek).not.toHaveBeenCalled()
    fireEvent.change(field, { target: { value: '1:11.5' } })
    fireEvent.submit(field.closest('form')!)
    expect(onSeek).toHaveBeenCalledWith(71.5)
    expect(document.activeElement).toBe(screen.getByRole('button', { name: /Go to time/ }))
  })
  it('seeks from the timeline without navigating to the next file in the preview dialog', () => {
    const { onSeek, outerKey } = setup()
    fireEvent.keyDown(screen.getByRole('slider', { name: 'Seek video' }), { key: 'ArrowRight' })
    expect(onSeek).toHaveBeenCalledWith(17)
    expect(outerKey).not.toHaveBeenCalled()
  })
})
