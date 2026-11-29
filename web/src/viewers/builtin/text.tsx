import { useQuery } from '@tanstack/react-query'
import { Markdown } from '../../lib/markdown'
import { csvDelimiter, looksBinary, parseCsv } from '../../lib/preview'
import { MediaFallback, PreviewLoading } from '../common'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'

export const TEXT_FETCH_LIMIT = 512 * 1024
const TEXT_SHOW_LIMIT = 200_000
const CSV_ROWS = 500

/** The bytes aren't text after all (a binary file with a text-like name). */
class NotTextError extends Error {
  constructor() {
    super('Not text')
    this.name = 'NotTextError'
  }
}

/** Load the bytes as text, or the extracted text when the file is big or can't be fetched. */
async function loadTextBody(s: MediaSource, signal: AbortSignal): Promise<{ text: string; truncated: boolean }> {
  if (s.size <= TEXT_FETCH_LIMIT) {
    try {
      // The signed URL directly (the bucket allows CORS GET); the redirecting URL if that fails.
      const url = s.resolveSrc ? await s.resolveSrc(signal).catch(() => s.src) : s.src
      const r = await fetch(url, { signal, credentials: url === s.src ? 'same-origin' : 'omit' })
      if (r.ok) {
        const text = await r.text()
        // A binary file behind a text name (a .usd that's really USDC): don't show the noise.
        if (looksBinary(text)) throw new NotTextError()
        return { text, truncated: false }
      }
    } catch (e) {
      if ((e as Error).name === 'AbortError' || e instanceof NotTextError) throw e
    }
  }
  if (!s.loadChunks) throw new Error('No text available')
  const text = [...(await s.loadChunks())]
    .sort((a, b) => a.ordinal - b.ordinal)
    .map((c) => c.content)
    .join('\n')
  return { text: text.slice(0, TEXT_SHOW_LIMIT), truncated: text.length > TEXT_SHOW_LIMIT || s.size > TEXT_FETCH_LIMIT }
}

export function TextPreview({ source: s, large, as }: { source: MediaSource; large: boolean; as: 'markdown' | 'csv' | 'text' }) {
  const q = useQuery({
    queryKey: s.textKey,
    staleTime: 60_000,
    queryFn: ({ signal }) => loadTextBody(s, signal),
    retry: (n, e) => !(e instanceof NotTextError) && n < 2,
  })
  if (q.isPending) return <PreviewLoading block />
  if (q.error instanceof NotTextError) return <MediaFallback name={s.name} mime={s.mime} kind={s.kind} thumbnailSrc={s.thumbnailSrc} large={large} downloadHref={large ? s.downloadHref : undefined} />
  if (q.isError) return <MediaFallback name={s.name} mime={s.mime} kind={s.kind} large={large} reason="The text of this file isn’t available yet." downloadHref={large ? s.downloadHref : undefined} />
  const { text, truncated } = q.data
  const note = truncated && <div className="preview-note">Showing the beginning of the file. Download it to see everything.</div>

  if (as === 'markdown') {
    return (
      <div className={`preview preview-text preview-md ${large ? 'is-large' : ''}`}>
        <div className="preview-scroll">
          <Markdown source={text} />
        </div>
        {note}
      </div>
    )
  }
  if (as === 'csv') return <CsvTable text={text} name={s.name} large={large} truncated={truncated} />
  return (
    <div className={`preview preview-text ${large ? 'is-large' : ''}`}>
      <pre>{text || ' '}</pre>
      {note}
    </div>
  )
}

function CsvTable({ text, name, large, truncated }: { text: string; name: string; large: boolean; truncated: boolean }) {
  const { rows, truncated: cut } = parseCsv(text, { delimiter: csvDelimiter(name, text), maxRows: CSV_ROWS + 1 })
  const [head, ...body] = rows
  if (!head) return <MediaFallback name={name} mime="text/csv" kind="file" large={large} reason="This file is empty." />
  const width = Math.max(head.length, ...body.map((r) => r.length))
  const cells = (r: string[]) => Array.from({ length: width }, (_, i) => r[i] ?? '')
  return (
    <div className={`preview preview-text preview-csv ${large ? 'is-large' : ''}`}>
      <div className="preview-scroll">
        <table className="csv">
          <thead>
            <tr>
              {cells(head).map((c, i) => (
                <th key={i} scope="col">
                  {c}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {body.map((r, k) => (
              <tr key={k}>
                {cells(r).map((c, i) => (
                  <td key={i}>{c}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {(cut || truncated) && <div className="preview-note">Showing the first {Math.min(body.length, CSV_ROWS)} rows. Download the file to see everything.</div>}
    </div>
  )
}

/** Markdown, rendered. */
export function MarkdownViewer({ source, large }: ViewerProps) {
  return <TextPreview source={source} large={large} as="markdown" />
}

/** CSV and TSV as a table. */
export function CsvViewer({ source, large }: ViewerProps) {
  return <TextPreview source={source} large={large} as="csv" />
}

/** Plain text and code. */
export function TextViewer({ source, large }: ViewerProps) {
  return <TextPreview source={source} large={large} as="text" />
}
