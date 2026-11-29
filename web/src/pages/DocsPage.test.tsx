import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { DocsPage } from './DocsPage'

function at(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="docs" element={<DocsPage />} />
        <Route path="docs/:slug" element={<DocsPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('DocsPage', () => {
  it('opens on Start here, with every page in the navigation', () => {
    at('/docs')
    expect(screen.getByRole('heading', { level: 1, name: 'Start here' })).toBeTruthy()
    const nav = screen.getByRole('complementary', { name: 'Documentation' })
    expect(within(nav).getByRole('link', { name: 'HTTP API reference' })).toBeTruthy()
    expect(within(nav).getByRole('link', { name: 'MCP for the drive' })).toBeTruthy()
    expect(within(nav).getByRole('link', { name: 'Start here' }).getAttribute('aria-current')).toBe('page')
  })

  it('keeps /docs/api, the old address of the reference', () => {
    at('/docs/api')
    expect(screen.getByRole('heading', { level: 1, name: 'HTTP API reference' })).toBeTruthy()
    expect(document.getElementById('share-links')).toBeTruthy()
  })

  it('shows method badges and copy buttons, and never a real token', () => {
    const { container } = at('/docs/files')
    expect(container.querySelectorAll('.docs-method').length).toBeGreaterThan(3)
    expect(container.querySelectorAll('.docs-code .docs-copy').length).toBeGreaterThan(1)
    expect(container.textContent).not.toMatch(/odt_[A-Za-z0-9_-]{20,}/)
  })

  it('switches every example to the language picked', () => {
    const { container } = at('/docs/files')
    const python = screen.getAllByRole('tab', { name: 'Python' })
    expect(python.length).toBeGreaterThan(0)
    fireEvent.click(python[0]!)
    for (const tabs of container.querySelectorAll('[role=tablist]')) {
      const on = tabs.querySelector('[aria-selected=true]')
      if (tabs.textContent?.includes('Python')) expect(on?.textContent).toBe('Python')
    }
  })

  it('searches across pages', () => {
    at('/docs/start')
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search the docs' }), { target: { value: 'webhook signature' } })
    const results = screen.getByRole('listbox')
    expect(within(results).getAllByRole('option').length).toBeGreaterThan(0)
    expect(results.textContent).toMatch(/Webhooks/)
  })

  it('sends an unknown page to Start here', () => {
    at('/docs/no-such-page')
    expect(screen.getByRole('heading', { level: 1, name: 'Start here' })).toBeTruthy()
  })
})
