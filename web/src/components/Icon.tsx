import type { SVGProps } from 'react'

// A small, consistent stroke icon set (24 grid, 1.6 stroke). Inline so the
// bundle carries no icon font and icons inherit currentColor.
const P: Record<string, string> = {
  folder: 'M3.5 7.2A1.7 1.7 0 0 1 5.2 5.5h4.1l2 2.2h7.5a1.7 1.7 0 0 1 1.7 1.7v8.9a1.7 1.7 0 0 1-1.7 1.7H5.2a1.7 1.7 0 0 1-1.7-1.7z',
  file: 'M6.5 3.5h7l4 4v12a1 1 0 0 1-1 1h-10a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1zM13.5 3.5v4h4',
  search: 'M10.8 17.1a6.3 6.3 0 1 0 0-12.6 6.3 6.3 0 0 0 0 12.6zM15.4 15.4l4.6 4.6',
  plus: 'M12 5v14M5 12h14',
  upload: 'M12 15.5V4.5M7.5 9 12 4.5 16.5 9M4.5 15v3.5a1 1 0 0 0 1 1h13a1 1 0 0 0 1-1V15',
  download: 'M12 4.5v11M7.5 11l4.5 4.5 4.5-4.5M4.5 15v3.5a1 1 0 0 0 1 1h13a1 1 0 0 0 1-1V15',
  trash: 'M4.5 6.5h15M9.5 6.5V4.8a.8.8 0 0 1 .8-.8h3.4a.8.8 0 0 1 .8.8v1.7M6.5 6.5l.8 12.2a1.3 1.3 0 0 0 1.3 1.3h6.8a1.3 1.3 0 0 0 1.3-1.3l.8-12.2M10 10v6.5M14 10v6.5',
  restore: 'M4.5 12a7.5 7.5 0 1 0 2.2-5.3L4.5 9M4.5 4.5V9H9',
  share: 'M15.5 8.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM8 14.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM15.5 20.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM10.2 13.3l3.2 2M13.4 7.7l-3.2 2',
  link: 'M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1',
  // A tag (labels and properties on files and folders).
  tag: 'M4.5 3.5h6.1a1 1 0 0 1 .7.3l8.9 8.9a1 1 0 0 1 0 1.4l-6.1 6.1a1 1 0 0 1-1.4 0L3.8 11.3a1 1 0 0 1-.3-.7V4.5a1 1 0 0 1 1-1zM8.3 8.3h.01',
  filter: 'M4 6.5h16M7 12h10M10 17.5h4',
  // A file automation keeps up to date (managed files).
  bot: 'M8 8.5h8a2.5 2.5 0 0 1 2.5 2.5v5a2.5 2.5 0 0 1-2.5 2.5H8A2.5 2.5 0 0 1 5.5 16v-5A2.5 2.5 0 0 1 8 8.5zM12 8.5v-3M12 5.5h.01M9.6 13.2h.01M14.4 13.2h.01M3.5 12.5v2M20.5 12.5v2',
  lock: 'M6.5 10.5h11a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1v-7a1 1 0 0 1 1-1zM8.5 10.5V8a3.5 3.5 0 0 1 7 0v2.5',
  users: 'M9 11a3.2 3.2 0 1 0 0-6.4A3.2 3.2 0 0 0 9 11zM3.5 19.5c.4-3.2 2.7-5.2 5.5-5.2s5.1 2 5.5 5.2M15.5 4.8a3.2 3.2 0 0 1 0 6M17 14.5c2 .5 3.2 2.3 3.5 5',
  user: 'M12 11.5a3.6 3.6 0 1 0 0-7.2 3.6 3.6 0 0 0 0 7.2zM5 20c.5-3.8 3.4-6 7-6s6.5 2.2 7 6',
  clock: 'M12 20.5a8.5 8.5 0 1 0 0-17 8.5 8.5 0 0 0 0 17zM12 7.5V12l3 2',
  inbox: 'M4 13.5 6.3 5.6a1.5 1.5 0 0 1 1.4-1.1h8.6a1.5 1.5 0 0 1 1.4 1.1L20 13.5M4 13.5v5a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-5M4 13.5h4.5l1.2 2h4.6l1.2-2H20',
  drive: 'M4 14.5 6.6 6a1.5 1.5 0 0 1 1.4-1h8a1.5 1.5 0 0 1 1.4 1L20 14.5M4 14.5v3.5a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 18v-3.5M4 14.5h16M16.5 17h.01',
  shield: 'M12 3.5 5 6.3v5.4c0 4.2 2.9 7.6 7 8.8 4.1-1.2 7-4.6 7-8.8V6.3z',
  key: 'M14.5 13.5a5 5 0 1 0-4.6-3L3.5 17v3.5H7v-2h2v-2h2l1.2-1.2a5 5 0 0 0 2.3.2zM16.2 7.8h.01',
  activity: 'M3.5 12h3.5l2.5-6 5 12 2.5-6h3.5',
  bell: 'M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 2h-15zM10 20.5a2 2 0 0 0 4 0',
  'chevron-right': 'M9.5 6l6 6-6 6',
  'chevron-left': 'M14.5 6l-6 6 6 6',
  'chevron-down': 'M6 9.5l6 6 6-6',
  'chevron-up': 'M6 14.5l6-6 6 6',
  x: 'M6 6l12 12M18 6 6 18',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  'arrow-right': 'M5 12h14M13 6l6 6-6 6',
  more: 'M5.5 12h.01M12 12h.01M18.5 12h.01',
  list: 'M8.5 6.5h11M8.5 12h11M8.5 17.5h11M4.5 6.5h.01M4.5 12h.01M4.5 17.5h.01',
  grid: 'M4.5 4.5h6v6h-6zM13.5 4.5h6v6h-6zM4.5 13.5h6v6h-6zM13.5 13.5h6v6h-6z',
  // Tag columns: a table with its column rules.
  columns: 'M4.5 5h15v14h-15zM10 5v14M15 5v14',
  // Columns of cards (the tag board).
  board: 'M4.5 4.5h4.5v11h-4.5zM10.75 4.5h4.5v15h-4.5zM17 4.5h2.5v7.5H17z',
  // Sections under headings (group by).
  group: 'M4.5 5.5h15M7.5 9.5h12M7.5 12.5h12M4.5 16h15M7.5 19.5h12',
  panel: 'M4.5 5.5h15a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1h-15a1 1 0 0 1-1-1v-11a1 1 0 0 1 1-1zM14.5 5.5v13',
  pencil: 'M14.5 5.5l4 4M4.5 19.5l1-4.5L15.8 4.7a1.4 1.4 0 0 1 2 0l1.5 1.5a1.4 1.4 0 0 1 0 2L9 18.5z',
  move: 'M3.5 7.2A1.7 1.7 0 0 1 5.2 5.5h4.1l2 2.2h7.5a1.7 1.7 0 0 1 1.7 1.7v8.9a1.7 1.7 0 0 1-1.7 1.7H5.2a1.7 1.7 0 0 1-1.7-1.7zM10 14h6M13.5 11.5 16 14l-2.5 2.5',
  'folder-plus': 'M3.5 7.2A1.7 1.7 0 0 1 5.2 5.5h4.1l2 2.2h7.5a1.7 1.7 0 0 1 1.7 1.7v8.9a1.7 1.7 0 0 1-1.7 1.7H5.2a1.7 1.7 0 0 1-1.7-1.7zM12 11v6M9 14h6',
  copy: 'M9 9h9.5a1 1 0 0 1 1 1v9.5a1 1 0 0 1-1 1H9a1 1 0 0 1-1-1V10a1 1 0 0 1 1-1zM16 9V5.5a1 1 0 0 0-1-1H5.5a1 1 0 0 0-1 1V15a1 1 0 0 0 1 1H8',
  eye: 'M2.5 12s3.5-6.5 9.5-6.5 9.5 6.5 9.5 6.5-3.5 6.5-9.5 6.5S2.5 12 2.5 12zM12 14.8a2.8 2.8 0 1 0 0-5.6 2.8 2.8 0 0 0 0 5.6z',
  sun: 'M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM12 2.5v2M12 19.5v2M4.6 4.6 6 6M18 18l1.4 1.4M2.5 12h2M19.5 12h2M4.6 19.4 6 18M18 6l1.4-1.4',
  moon: 'M19.5 14.5A7.5 7.5 0 0 1 9.5 4.5a7.5 7.5 0 1 0 10 10z',
  monitor: 'M4.5 5h15a1 1 0 0 1 1 1v9.5a1 1 0 0 1-1 1h-15a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1zM9 20h6M12 16.5V20',
  logout: 'M14.5 4.5h3a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-3M10 16.5 5.5 12 10 7.5M5.5 12h10',
  alert: 'M12 4 2.8 19.5h18.4zM12 10v4.5M12 17h.01',
  info: 'M12 20.5a8.5 8.5 0 1 0 0-17 8.5 8.5 0 0 0 0 17zM12 11v5.5M12 8h.01',
  refresh: 'M19.5 12a7.5 7.5 0 0 1-13.2 4.9M4.5 12a7.5 7.5 0 0 1 13.2-4.9M17.7 4v3.1h-3.1M6.3 20v-3.1h3.1',
  external: 'M13.5 4.5h6v6M19.5 4.5 11 13M17.5 14v4.5a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1v-11a1 1 0 0 1 1-1H10',
  history: 'M4.5 12a7.5 7.5 0 1 0 2.2-5.3L4.5 9M4.5 4.5V9H9M12 8v4l2.8 1.7',
  menu: 'M4.5 7h15M4.5 12h15M4.5 17h15',
  globe: 'M12 20.5a8.5 8.5 0 1 0 0-17 8.5 8.5 0 0 0 0 17zM3.5 12h17M12 3.5c2.3 2.4 3.4 5.2 3.4 8.5s-1.1 6.1-3.4 8.5c-2.3-2.4-3.4-5.2-3.4-8.5s1.1-6.1 3.4-8.5z',
  image: 'M5 4.5h14a.5.5 0 0 1 .5.5v14a.5.5 0 0 1-.5.5H5a.5.5 0 0 1-.5-.5V5a.5.5 0 0 1 .5-.5zM4.5 16l4.5-4.5 4 4 2.5-2.5 4 4M15 9.5h.01',
  play: 'M8 5.5v13l10.5-6.5z',
  pause: 'M7 5.5h3.5v13H7zM13.5 5.5H17v13h-3.5z',
  // A frame back or forward: a bar and a play triangle.
  'frame-back': 'M7 6v12M18 6.5v11L10 12z',
  'frame-forward': 'M17 6v12M6 6.5v11l8-5.5z',
  volume: 'M4.5 9.5h3l4.5-4v13l-4.5-4h-3zM15.5 9.5a3.5 3.5 0 0 1 0 5M18 7a7 7 0 0 1 0 10',
  muted: 'M4.5 9.5h3l4.5-4v13l-4.5-4h-3zM16 9.5l5 5M21 9.5l-5 5',
  music: 'M9 18a2.5 2.5 0 1 1-2.5-2.5H9zM9 18V5.5l10-2v12M19 15.5a2.5 2.5 0 1 1-2.5-2.5H19z',
  cube: 'M12 3 4.5 7.2v9.6L12 21l7.5-4.2V7.2zM4.5 7.2 12 11.5l7.5-4.3M12 11.5V21',
  ruler: 'M3.5 16.5 16.5 3.5l4 4-13 13zM7 13l1.5 1.5M10 10l1.5 1.5M13 7l1.5 1.5',
  archive: 'M4 5h16v4H4zM5.5 9v10.5h13V9M10 13h4',
  sheet: 'M4.5 4.5h15v15h-15zM4.5 9.5h15M4.5 14.5h15M10 4.5v15',
  slides: 'M3.5 5h17v11h-17zM12 16v3.5M8.5 19.5h7',
  code: 'M9 7.5 4.5 12 9 16.5M15 7.5l4.5 4.5-4.5 4.5',
  doc: 'M6.5 3.5h7l4 4v12a1 1 0 0 1-1 1h-10a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1zM13.5 3.5v4h4M8.5 12h7M8.5 15h7M8.5 18h4',
  text: 'M6.5 3.5h7l4 4v12a1 1 0 0 1-1 1h-10a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1zM13.5 3.5v4h4M8.5 12.5h7M8.5 16h5',
  stats: 'M4.5 19.5v-6M9.5 19.5V9M14.5 19.5v-9M19.5 19.5V4.5',
  section: 'M7 5H4v14h3m10-14h3v14h-3M8 12h8',
  repeat: 'M4 10V8a2 2 0 0 1 2-2h12m-3-3 3 3-3 3M20 14v2a2 2 0 0 1-2 2H6m3 3-3-3 3-3',
  pip: 'M3 5h18v14H3zM12 11h7v6h-7z',
  maximize: 'M14.5 4.5h5v5M19.5 4.5 13.5 10.5M9.5 19.5h-5v-5M4.5 19.5l6-6',
  minimize: 'M19.5 4.5l-5.5 5.5M14 5.5V10h4.5M4.5 19.5l5.5-5.5M10 18.5V14H5.5',
  'check-circle': 'M12 20.5a8.5 8.5 0 1 0 0-17 8.5 8.5 0 0 0 0 17zM8.5 12.3l2.4 2.4 4.6-4.9',
  'x-circle': 'M12 20.5a8.5 8.5 0 1 0 0-17 8.5 8.5 0 0 0 0 17zM9.2 9.2l5.6 5.6M14.8 9.2l-5.6 5.6',
  'minus-circle': 'M12 20.5a8.5 8.5 0 1 0 0-17 8.5 8.5 0 0 0 0 17zM8.5 12h7',
  pin: 'M9 3.5h6l-.9 5.6 3.4 3.4v1.6h-11v-1.6l3.4-3.4zM12 14.1v6.4',
  map: 'M9 4.5 3.5 6.5v13l5.5-2 6 2 5.5-2v-13l-5.5 2-6-2zM9 4.5v13M15 6.5v13',
  place: 'M12 21s-6.5-5.6-6.5-11a6.5 6.5 0 0 1 13 0c0 5.4-6.5 11-6.5 11zM12 12.4a2.4 2.4 0 1 0 0-4.8 2.4 2.4 0 0 0 0 4.8z',
  'rotate-ccw': 'M4 4v5h5M4.6 13.5A7.5 7.5 0 1 0 6.3 6.3L4 9',
  'rotate-cw': 'M20 4v5h-5M19.4 13.5a7.5 7.5 0 1 1-1.7-7.2L20 9',
  // Same shape as pin; drawn filled to show "pinned".
  'pin-filled': 'M9 3.5h6l-.9 5.6 3.4 3.4v1.6h-11v-1.6l3.4-3.4zM12 14.1v6.4',
  // Generated folders and files (transforms): a four-point spark, "made from something".
  generated: 'M12 3.5c.6 4.3 2.2 5.9 6.5 6.5-4.3.6-5.9 2.2-6.5 6.5-.6-4.3-2.2-5.9-6.5-6.5 4.3-.6 5.9-2.2 6.5-6.5zM18 16.5c.2 1.6.9 2.3 2.5 2.5-1.6.2-2.3.9-2.5 2.5-.2-1.6-.9-2.3-2.5-2.5 1.6-.2 2.3-.9 2.5-2.5z',
  // The corner badge on shortcuts: a curved "goes elsewhere" arrow.
  shortcut: 'M7 17c0-5 3-8 9-8M12.5 5.5 16 9l-3.5 3.5',
  'link-broken': 'M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7M4 4l16 16',}

const FILLED = new Set(['play', 'pause', 'pin-filled'])

export type IconName = keyof typeof P | string

export function Icon({ name, size = 18, strokeWidth = 1.6, ...rest }: { name: IconName; size?: number; strokeWidth?: number } & SVGProps<SVGSVGElement>) {
  const d = P[name] ?? P.file
  const filled = FILLED.has(name)
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill={filled ? 'currentColor' : 'none'}
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      <path d={d} />
    </svg>
  )
}
