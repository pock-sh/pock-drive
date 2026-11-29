import type { NodeKind } from '../api/types'

// The shape every registered extension shares (viewers now; wizard entry points
// and script actions later, docs/roadmap/00-overview.md §4.1). Matching is pure
// and synchronous: nothing here fetches.

/** What a file's first bytes say it is (a SQLite header's application id and schema level). */
export interface Signature {
  format: 'sqlite'
  application_id: number
  /** application_id as four printable ASCII letters ("OPRJ"), when it is that. */
  app?: string
  user_version: number
}

/** The cheap facts a matcher sees about an item. */
export interface ExtensionTarget {
  kind: NodeKind
  name: string
  /** Lower case, no dot ('' for none). */
  ext: string
  /** Lower case, parameters stripped. */
  mime: string
  /** undefined: not read yet; null: read, nothing recognised. */
  signature?: Signature | null
}

export interface TargetMatch<T extends ExtensionTarget = ExtensionTarget> {
  nodeKinds?: NodeKind[]
  /** Lower case, no dot. With `mimes`, either may match. */
  extensions?: string[]
  /** Exact, or a whole family as 'image/*'. */
  mimes?: string[]
  /** All given fields must agree; `userVersion` is an inclusive [min, max]. */
  signature?: { format: 'sqlite'; app?: string; userVersion?: [number, number] }
  /** For rules the fields can't say. Pure: no I/O. */
  test?: (t: T) => boolean
}

/** 'pending': everything else matches but the signature isn't known yet. */
export type MatchResult = 'yes' | 'no' | 'pending'
