import { Dialog } from './Dialog'
import { ALT, Kbd, MOD } from './ui'

const GROUPS: { title: string; rows: [string[], string][] }[] = [
  {
    title: 'Anywhere',
    rows: [
      [['/'], 'Search'],
      [[MOD, 'K'], 'Search, even while typing'],
      [['?'], 'Show these shortcuts'],
    ],
  },
  {
    title: 'Notifications (when the bell is shown)',
    rows: [
      [['N'], 'Open or close the notifications'],
      [['J', 'K'], 'Move between notifications'],
      [['Enter'], 'Open the notification'],
      [['E'], 'Done'],
      [['U'], 'Mark read or unread'],
      [['Esc'], 'Close and go back to the bell'],
    ],
  },
  {
    title: 'In the search box',
    rows: [
      [['↑', '↓'], 'Move through the names that match'],
      [['Enter'], 'Open the highlighted item, or search everything'],
      [['Shift', 'Enter'], 'Search everything'],
      [[MOD, 'Enter'], 'Open the highlighted item in a new tab'],
      [[ALT, 'Enter'], 'Show the highlighted file in its folder, without previewing it'],
      [['Esc'], 'Close the list, then clear the box'],
    ],
  },
  {
    title: 'In a folder',
    rows: [
      [['↑', '↓'], 'Move between items (← → in grid view)'],
      [['Shift', '↑'], 'Extend the selection'],
      [[MOD, 'A'], 'Select everything'],
      [['Esc'], 'Clear the selection'],
      [['Enter'], 'Open the folder or preview the file'],
      [['Space'], 'Show or hide details'],
      [['F2'], 'Rename'],
      [['Delete'], 'Move to trash'],
      [[MOD, '↑'], 'Go to the parent folder'],
      [['Shift', 'F10'], 'Open the actions menu'],
      [['Shift', 'P'], 'Pin or unpin the highlighted folder (or this one) in the sidebar'],
    ],
  },
  {
    title: 'In the Pinned list',
    rows: [
      [['Alt', '↑', '↓'], 'Move the pin up or down'],
      [['Shift', 'P'], 'Unpin'],
    ],
  },
]

export function ShortcutsDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onClose={onClose} title="Keyboard shortcuts" size="s">
      <div className="shortcuts">
        {GROUPS.map((g) => (
          <section key={g.title}>
            <h3 className="shortcuts-title">{g.title}</h3>
            <dl>
              {g.rows.map(([keys, what]) => (
                <div key={what} className="shortcut-row">
                  <dt>
                    {keys.map((k) => (
                      <Kbd key={k}>{k}</Kbd>
                    ))}
                  </dt>
                  <dd>{what}</dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </div>
    </Dialog>
  )
}
