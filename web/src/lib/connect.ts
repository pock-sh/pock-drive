// The /connect wizard's instructions: what to paste where, for each kind of
// connection. Pure functions of the addresses and the new token, so the
// snippets are tested exactly as people copy them.

export type Target = 'mac' | 'windows' | 'mcp' | 'api'

export const TARGETS: Target[] = ['mac', 'windows', 'mcp', 'api']

export function isTarget(v: string | null | undefined): v is Target {
  return !!v && (TARGETS as string[]).includes(v)
}

/** The computer the page is open on, as the likely first choice. */
export function detectTarget(ua: string): Target {
  if (/Windows/i.test(ua)) return 'windows'
  if (/Macintosh|Mac OS X/i.test(ua)) return 'mac'
  return 'mcp'
}

/** Defaults for the token each kind of connection gets. */
export function tokenDefaults(t: Target): { name: string; readOnly: boolean } {
  switch (t) {
    case 'mac':
      return { name: 'Mac (Finder)', readOnly: false }
    case 'windows':
      return { name: 'Windows (File Explorer)', readOnly: false }
    case 'mcp':
      return { name: 'AI assistant', readOnly: true }
    case 'api':
      return { name: 'Script', readOnly: true }
  }
}

export type McpClient = 'claude-code' | 'claude-desktop' | 'cursor' | 'vscode' | 'other'

export const MCP_CLIENTS: { id: McpClient; label: string }[] = [
  { id: 'claude-code', label: 'Claude Code' },
  { id: 'claude-desktop', label: 'Claude Desktop' },
  { id: 'cursor', label: 'Cursor' },
  { id: 'vscode', label: 'VS Code' },
  { id: 'other', label: 'Other' },
]

const SERVER = 'pock-drive'

/** `server` names the entry (the drive's by default); `headers` go after Authorization. */
export function mcpSnippet(client: McpClient, url: string, token: string, opts: { server?: string; headers?: Record<string, string> } = {}): string {
  const server = opts.server ?? SERVER
  const extra = Object.entries(opts.headers ?? {})
  const auth = `Bearer ${token}`
  const headers = { Authorization: auth, ...opts.headers }
  const json = (v: unknown) => JSON.stringify(v, null, 2)
  switch (client) {
    case 'claude-code':
      return `claude mcp add --transport http ${server} ${url} --header "Authorization: ${auth}"${extra.map(([k, v]) => ` --header "${k}: ${v}"`).join('')}`
    case 'claude-desktop':
      // Claude Desktop's config file runs local servers; mcp-remote bridges to
      // ours. The header goes through env without spaces in the args, which
      // npx on Windows splits.
      return json({
        mcpServers: {
          [server]: {
            command: 'npx',
            args: ['-y', 'mcp-remote', url, '--header', 'Authorization:${AUTH_HEADER}', ...extra.flatMap(([k, v]) => ['--header', `${k}:${v}`])],
            env: { AUTH_HEADER: auth },
          },
        },
      })
    case 'cursor':
      return json({ mcpServers: { [server]: { url, headers } } })
    case 'vscode':
      return json({ servers: { [server]: { type: 'http', url, headers } } })
    case 'other':
      return [`URL:     ${url}`, `Header:  Authorization: ${auth}`, ...extra.map(([k, v]) => `Header:  ${k}: ${v}`), 'Transport: Streamable HTTP'].join('\n')
  }
}

/** Maps the drive to a letter from Command Prompt or PowerShell. */
export function windowsNetUse(dav: string, token: string, letter = 'W'): string {
  return `net use ${letter}: ${dav} /user:pock "${token}" /persistent:yes`
}

/** Windows 10 refuses WebDAV files over 50 MB; this lifts it to the 4 GB maximum
 *  (Windows 11's default). Run as administrator. */
export const WINDOWS_SIZE_FIX = [
  'reg add HKLM\\SYSTEM\\CurrentControlSet\\Services\\WebClient\\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f',
  'net stop webclient',
  'net start webclient',
].join('\n')

export function apiSnippets(origin: string, token: string): { shell: string; python: string } {
  return {
    shell: [
      `export POCK_DRIVE_TOKEN="${token}"`,
      '',
      '# Who am I?',
      `curl -H "Authorization: Bearer $POCK_DRIVE_TOKEN" ${origin}/api/v1/me`,
      '',
      '# Search the drive',
      `curl -G -H "Authorization: Bearer $POCK_DRIVE_TOKEN" ${origin}/api/v1/search --data-urlencode "q=floor plan"`,
    ].join('\n'),
    python: [
      'import os, requests',
      '',
      `drive = "${origin}/api/v1"`,
      'headers = {"Authorization": f"Bearer {os.environ[\'POCK_DRIVE_TOKEN\']}"}',
      '',
      'me = requests.get(f"{drive}/me", headers=headers).json()',
      'hits = requests.get(f"{drive}/search", params={"q": "floor plan"}, headers=headers).json()',
    ].join('\n'),
  }
}

/** Has the token been used since it was made? The wizard's "connected" check. */
export function usedSince(lastUsed: string | null | undefined, created: string): boolean {
  return !!lastUsed && Date.parse(lastUsed) >= Date.parse(created)
}
