import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'

// (The test config turns CSS off, so the sheets are read from disk.)
const sheet = (name: string) => readFileSync(join(process.cwd(), 'src/styles', name), 'utf8')
const app = sheet('app.css')
const notifications = sheet('notifications.css')
const search = sheet('search.css')

// The stacking order of what floats over the app. Native modal dialogs
// (Dialog, the preview) use showModal(): the browser's
// top layer, above every z-index here, so they are not in this list.

/** The z-index a rule gives `selector` (first exact match, in or out of a media query). */
function z(css: string, selector: string): number {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const m = new RegExp(`(?:^|[}\\n])\\s*${esc}\\s*\\{[^}]*?z-index:\\s*(\\d+)`, 'm').exec(css)
  if (!m) throw new Error(`no z-index for ${selector}`)
  return Number(m[1])
}

describe('stacking', () => {
  const table = {
    skipLink: z(app, '.skip-link'),
    toasts: z(app, '.toasts'),
    menu: z(app, '.menu'),
    phoneSidebar: z(app, '.sidebar'),
    phoneScrim: z(app, '.nav-open .scrim'),
    bellPanel: z(notifications, '.notif-panel'),
    searchDropdown: z(app, '.sq'),
    uploadTray: z(app, '.tray'),
  }

  it('menus open above the phone sidebar and its scrim (a pin’s ⋯ there), below toasts', () => {
    expect(table.menu).toBeGreaterThan(table.phoneSidebar)
    expect(table.phoneSidebar).toBeGreaterThan(table.phoneScrim)
    expect(table.toasts).toBeGreaterThan(table.menu)
    expect(table.skipLink).toBeGreaterThan(table.toasts)
  })

  it('the top bar’s popovers sit under the phone scrim and over the page’s own floating parts', () => {
    expect(table.phoneScrim).toBeGreaterThan(table.bellPanel)
    expect(table.bellPanel).toBeGreaterThanOrEqual(table.searchDropdown)
    expect(table.searchDropdown).toBeGreaterThan(table.uploadTray)
    expect(table.menu).toBeGreaterThan(table.bellPanel)
  })

  it('the search dropdown keeps its own layer at phone width (the stylesheet only moves it)', () => {
    expect(search).not.toMatch(/\.sq-v2\s*\{[^}]*z-index/)
  })
})
