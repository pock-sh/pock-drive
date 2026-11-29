// Managed folders (docs/api.md "Managed folders"): a service owns a folder's
// structure. Everyone else can open, download, tag and share what is inside,
// and save new versions of files, but not add, rename, move or remove items.
// Someone who can manage the folder may override after confirming (the
// server's 423 goes through the same question as managed files); for
// everyone else the controls are off and say why.
import type { ManagedTree } from '../api/types'

type WithTree = { managed_tree?: ManagedTree | null } | null | undefined

/** The service's label: `the service “Library service”`. */
export function treeServiceLabel(t: ManagedTree): string {
  return `the service “${t.managed_by.name}”`
}

/** Structure changes here are refused and the caller can't override them. */
export function treeLocked(n: WithTree): boolean {
  const t = n?.managed_tree
  return !!t && !t.yours && !t.can_force
}

/** Structure changes here need the service, or a confirmed override. */
export function treeGuarded(n: WithTree): boolean {
  const t = n?.managed_tree
  return !!t && !t.yours
}

/** One sentence: who keeps the folder in order, and the service's note. */
export function treeSummary(t: ManagedTree): string {
  const where = t.root ? 'This folder' : t.folder ? `“${t.folder.name}”` : 'A folder above this one'
  return `${where} is managed by ${treeServiceLabel(t)}: only it adds, renames, moves or removes items${t.root ? ' here' : ' there'}.${t.message ? ` ${t.message}` : ''}`
}

/** Why the caller can't add to, or change, a node in a locked tree; null when they can. */
export function treeRefusal(n: WithTree): string | null {
  if (!treeLocked(n)) return null
  return treeSummary(n!.managed_tree!)
}
