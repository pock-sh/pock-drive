import type { IndexedState, NodeKind, TextChunk } from '../api/types'
import type { Renderer } from '../lib/preview'
import type { DerivativeTarget } from '../components/AecPreview'

/** What a viewer reads a file through (drive node or share link): moved from components/Preview.tsx. */
export interface MediaSource {
  id: string
  name: string
  mime: string
  size: number
  kind: NodeKind
  /** Same-origin URL that redirects to the signed object URL (inline disposition). */
  src: string
  /** The signed object URL itself (?redirect=0): for the PDF iframe and text fetches. */
  resolveSrc?: (signal?: AbortSignal) => Promise<string>
  thumbnailSrc?: string | null
  /** A video's still frame before it plays. */
  posterSrc?: string
  momentUrl?: (seconds: number) => string
  /** Cache key for text previews. */
  textKey: readonly unknown[]
  /** Extracted text (GET …/text), when there's an endpoint for it. */
  loadChunks?: () => Promise<TextChunk[]>
  /** Search status, to know whether extracted text exists. */
  indexed?: IndexedState
  /** Offered by the fallback when nothing can be shown. */
  downloadHref?: string
  /**
   * A signed URL that records a download (disposition=attachment: file.downloaded,
   * or a counted link use), for viewers that save part of a file (an archive entry).
   */
  resolveDownloadSrc?: (signal?: AbortSignal) => Promise<string>
  /** Downloads are counted against a share link's use limit: offer no way to save parts of the file outside that count. */
  downloadsCounted?: boolean
  /** Overrides the type-based choice. */
  renderer?: Renderer
  /** Drive files: the worker's previews, PDF pages and metadata (GET …/derivatives). */
  derivatives?: DerivativeTarget
}
