import type { ViewerDefinition, ViewerFile } from './types'

// Which candidate opens: a ?viewer=<id> link, else the person's remembered
// choice for this type on this device, else the best match. Ids that aren't
// candidates for the file are ignored, so a crafted link can't force a viewer.

/** Kept per person on a shared browser (`userId`); signed-out pages (links) keep their own. */
export const choiceStore = (userId?: string | null) => (userId ? `drive.viewer.choice.${userId}` : 'drive.viewer.choice')

/** The type a remembered choice is kept for: "sqlite:OPRJ", "ext:glb", "mime:text/plain". */
export function typeKey(f: Pick<ViewerFile, 'signature' | 'ext' | 'mime'>): string {
  if (f.signature?.app) return `${f.signature.format}:${f.signature.app}`
  if (f.ext) return `ext:${f.ext}`
  return `mime:${f.mime}`
}

function readAll(userId?: string | null): Record<string, string> {
  try {
    const raw = localStorage.getItem(choiceStore(userId))
    const v = raw ? (JSON.parse(raw) as unknown) : null
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, string>) : {}
  } catch {
    return {}
  }
}

export function rememberedChoice(key: string, userId?: string | null): string | null {
  const v = readAll(userId)[key]
  return typeof v === 'string' ? v : null
}

/** Remember (or with null, forget) the viewer for a type. Storage that throws is ignored. */
export function rememberChoice(key: string, id: string | null, userId?: string | null): void {
  try {
    const all = readAll(userId)
    if (id === null) delete all[key]
    else all[key] = id
    localStorage.setItem(choiceStore(userId), JSON.stringify(all))
  } catch {
    // Private mode or storage off: the choice lasts this visit only.
  }
}

/** The candidate to open: the link's, then the remembered one, then the first. */
export function pickViewer(candidates: readonly ViewerDefinition[], wanted: { param?: string | null; remembered?: string | null }): ViewerDefinition | undefined {
  const by = (id?: string | null) => (id ? candidates.find((c) => c.id === id) : undefined)
  return by(wanted.param) ?? by(wanted.remembered) ?? candidates[0]
}
