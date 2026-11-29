import { plural } from './format'
import type { UploadTask } from './upload'

/** What one batch on an upload link came to, said honestly once it has settled. */
export interface BatchOutcome {
  sent: number
  /** Failed for good: their rows stay below with Retry. */
  failed: string[]
  /** Stopped by the person before they went. */
  stopped: string[]
}

export function batchOutcome(tasks: readonly UploadTask[]): BatchOutcome {
  const out: BatchOutcome = { sent: 0, failed: [], stopped: [] }
  for (const t of tasks) {
    if (t.status === 'done') out.sent++
    else if (t.status === 'error') out.failed.push(t.name)
    else if (t.status === 'canceled') out.stopped.push(t.name)
  }
  return out
}

/** "a.png", "a.png and b.png", "a.png, b.png and 3 more". */
export function names(list: readonly string[], shown = 2): string {
  const q = list.map((n) => `“${n}”`)
  if (q.length <= shown + 1) return q.length > 1 ? `${q.slice(0, -1).join(', ')} and ${q[q.length - 1]}` : (q[0] ?? '')
  return `${q.slice(0, shown).join(', ')} and ${list.length - shown} more`
}

export function thanksHeadline(o: BatchOutcome): string {
  const all = o.sent + o.failed.length + o.stopped.length
  return all === o.sent ? `Thank you. ${plural(o.sent, 'file')} sent.` : `Thank you. ${o.sent} of ${plural(all, 'file')} sent.`
}

export function thanksDetail(o: BatchOutcome): string[] {
  if (o.failed.length + o.stopped.length === 0) return ['They’re with us now. Add more below, or close this page.']
  const lines: string[] = []
  if (o.failed.length > 0) lines.push(`${names(o.failed)} didn’t go. Try ${o.failed.length === 1 ? 'it' : 'them'} again below.`)
  if (o.stopped.length > 0) lines.push(`You stopped ${names(o.stopped)}, so ${o.stopped.length === 1 ? 'it wasn’t' : 'they weren’t'} sent.`)
  lines.push(`The ${o.sent === 1 ? 'file that went is' : 'files that went are'} with us now.`)
  return lines
}
