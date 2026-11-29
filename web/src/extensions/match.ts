import type { ExtensionTarget, MatchResult, Signature, TargetMatch } from './types'

// The one matcher for registered extensions (viewers today). Pure.

function mimeMatches(pattern: string, mime: string): boolean {
  if (pattern.endsWith('/*')) return mime.startsWith(pattern.slice(0, -1))
  return pattern === mime
}

function signatureMatches(rule: NonNullable<TargetMatch['signature']>, s: Signature): boolean {
  if (s.format !== rule.format) return false
  if (rule.app !== undefined && s.app !== rule.app) return false
  if (rule.userVersion && (s.user_version < rule.userVersion[0] || s.user_version > rule.userVersion[1])) return false
  return true
}

/** All present fields must hold (extensions or MIME types, then the signature, then `test`). */
export function matchTarget<T extends ExtensionTarget>(m: TargetMatch<T>, t: T): MatchResult {
  if (m.nodeKinds && !m.nodeKinds.includes(t.kind)) return 'no'
  if (m.extensions || m.mimes) {
    const byExt = !!m.extensions && t.ext !== '' && m.extensions.includes(t.ext)
    const byMime = !!m.mimes && t.mime !== '' && m.mimes.some((p) => mimeMatches(p, t.mime))
    if (!byExt && !byMime) return 'no'
  }
  if (m.test && !m.test(t)) return 'no'
  if (m.signature) {
    if (t.signature === undefined) return 'pending'
    if (t.signature === null || !signatureMatches(m.signature, t.signature)) return 'no'
  }
  return 'yes'
}

/** A MIME type as matchers see it: lower case, without parameters. */
export function bareMime(mime: string | null | undefined): string {
  return (mime ?? '').split(';')[0]!.trim().toLowerCase()
}
