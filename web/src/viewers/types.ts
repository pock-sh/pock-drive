import type { ComponentType, ReactNode } from 'react'
import type { DriveNode, IndexedState } from '../api/types'
import type { IconName } from '../components/Icon'
import type { ExtensionTarget, Signature, TargetMatch } from '../extensions/types'
import type { Renderer } from '../lib/preview'
import type { MediaSource } from './source'

export type { Signature } from '../extensions/types'

/**
 * Where a preview is drawn. 'drive': a file in the signed-in drive (side panel
 * or big preview); 'share' / 'embed': a share link.
 */
export type Surface = 'drive' | 'share' | 'embed'

/** Drive features a viewer may need, from GET /api/v1/config. */
export interface ViewerFeatures {
  databases?: { max_bytes: number }
}

/** What a matcher sees about a file. Nothing here needs a fetch. */
export interface ViewerFile extends ExtensionTarget {
  /** The MIME type exactly as the file carries it (the built-ins' rules read it so). */
  rawMime: string
  size: number
  surface: Surface
  /** The big preview (true) or a side panel / small card (false). */
  large: boolean
  features: ViewerFeatures
  /** The extracted-text endpoint exists (signed-in drive). */
  textAvailable: boolean
  indexed?: IndexedState
  /** The worker's derivatives (pictures, PDF pages, metadata) can be asked for. */
  hasDerivatives: boolean
  /** The source names its built-in renderer itself. */
  forced?: Renderer
}

export interface ViewerCapabilities {
  /** Hidden unless the drive has this feature on. */
  needs?: 'databases'
  /** The viewer fills the stage on its own: no file-info panel under it. */
  fullStage?: boolean
  /** The viewer puts the "view as" switch in its own header (ViewerProps.switcher). */
  placesSwitcher?: boolean
}

/** A viewer's deep-link state in the URL fragment. Must round-trip; bad input gives the defaults. */
export interface ViewerStateCodec<S> {
  parse(fragment: string | undefined): S
  serialize(state: S): string
}

export interface ViewerProps {
  source: MediaSource
  /** Drive surfaces only. */
  node?: DriveNode
  large: boolean
  /** The URL locator (#page=3, #t=83, #floor=…). */
  fragment?: string
  restricted?: boolean
  features: ViewerFeatures
  /** The file's signature when the host read it. */
  signature?: Signature | null
  /** What to show when there is nothing to draw: the thumbnail, or the file's icon. */
  fallback: ReactNode
  /** The viewer can't show this file after all: the host moves to the next candidate and says why. */
  onUnsupported: (reason: string) => void
  /** The "view as" switch, for viewers that place it themselves (capabilities.placesSwitcher). */
  switcher?: ReactNode
  /** Switch this file to another candidate viewer (by id), as the switch does. */
  onChoose?: (id: string) => void
  /** Ids of the other viewers this file can open in. */
  alternatives: { id: string; label: string }[]
}

export interface ViewerDefinition<S = unknown> {
  /** 'vendor.name': 'drive.image', 'drive.project'. Unique. */
  id: string
  /** What the switch calls it: "Image", "Database", "Project". */
  label: string
  icon?: IconName
  match: TargetMatch<ViewerFile>
  /** Higher wins; ties go to registration order. 300 content signature, 200 format, 100 generic, 10 extracted text. */
  priority: number
  /** Where it may run (default: everywhere). */
  surfaces?: Surface[]
  /**
   * In a side panel or small card: 'live' draws it (default), 'picture' shows the
   * fallback without loading the viewer, 'skip' leaves the file to the next viewer.
   */
  small?: 'live' | 'picture' | 'skip'
  capabilities?: ViewerCapabilities
  state?: ViewerStateCodec<S>
  /** A small viewer, in the main chunk (no spinner flash in the side panel). */
  component?: ComponentType<ViewerProps>
  /** A heavy viewer, its own chunk: `() => import('./project/ProjectViewer')`. */
  load?: () => Promise<{ default: ComponentType<ViewerProps> }>
}

/** Identity: keeps a definition's state type inferred. */
export function defineViewer<S>(d: ViewerDefinition<S>): ViewerDefinition<S> {
  return d
}
