// Helpers for the drive app (mount client): link codes and device health.

import type { Device } from '../api/types'

/** A device that hasn't checked in for this long is shown as offline. */
export const OFFLINE_AFTER_MS = 10 * 60_000

/**
 * Normalise a typed or pasted link code: case- and dash-insensitive, spaces
 * ignored. Eight characters become "ABCD-EFGH"; anything else is returned
 * uppercased so the server can say it isn't valid.
 */
export function normalizeCode(input: string): string {
  const raw = input.toUpperCase().replace(/[^A-Z0-9]/g, '')
  return raw.length === 8 ? `${raw.slice(0, 4)}-${raw.slice(4)}` : raw
}

export function isCompleteCode(input: string): boolean {
  return /^[A-Z0-9]{4}-[A-Z0-9]{4}$/.test(normalizeCode(input))
}

/** "9:05" for 545 s; "0:00" once it runs out. */
export function formatCountdown(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000))
  const m = Math.floor(s / 60)
  return `${m}:${String(s % 60).padStart(2, '0')}`
}

// The app's name, whatever computer it runs on; the platform is said apart
// (platformLabel). Early Windows and Mac builds put the platform in the
// client id, which still tells it when they report none.
const CLIENT_PLATFORM: Record<string, string> = {
  'pock-drive': '',
  'pock-drive-windows': 'windows',
  'pock-drive-mac': 'macos',
  'pock-drive-macos': 'macos',
  'pock-drive-linux': 'linux',
}

export function clientLabel(client: string): string {
  return client.toLowerCase() in CLIENT_PLATFORM ? 'Pock Drive' : client
}

const PLATFORM_LABEL: Record<string, string> = { windows: 'Windows', macos: 'macOS', linux: 'Linux' }

/** The operating system a device reported, or the one its client id implies; "" when unknown. */
export function platformOf(d: { platform?: string; client: string }): string {
  return d.platform || CLIENT_PLATFORM[d.client.toLowerCase()] || ''
}

export function platformLabel(platform: string): string {
  return PLATFORM_LABEL[platform] ?? platform
}

/** "Pock Drive on Windows", or just the app when the platform is unknown. */
export function appLabel(d: { platform?: string; client: string }): string {
  const p = platformOf(d)
  return p ? `${clientLabel(d.client)} on ${platformLabel(p)}` : clientLabel(d.client)
}

export type DeviceHealth = 'revoked' | 'offline' | 'error' | 'ok' | 'waiting'

/**
 * What to say about a device: unlinked, offline (no heartbeat for 10+ min),
 * reporting an error, healthy, or linked but never heard from.
 */
export function deviceHealth(d: Pick<Device, 'state' | 'error_code' | 'last_heartbeat_at' | 'revoked_at'>, now: Date = new Date()): DeviceHealth {
  if (d.revoked_at || d.state === 'revoked') return 'revoked'
  if (!d.last_heartbeat_at) return 'waiting'
  const age = now.getTime() - new Date(d.last_heartbeat_at).getTime()
  if (!(age < OFFLINE_AFTER_MS)) return 'offline'
  if (d.state === 'error' || d.error_code) return 'error'
  return 'ok'
}

export function stateLabel(state: string): string {
  if (!state) return 'Unknown'
  return state.charAt(0).toUpperCase() + state.slice(1).replace(/[_-]+/g, ' ')
}

export const HEALTH_LABEL: Record<DeviceHealth, string> = {
  revoked: 'Unlinked',
  offline: 'Offline',
  error: 'Error',
  ok: 'Online',
  waiting: 'Not connected yet',
}
