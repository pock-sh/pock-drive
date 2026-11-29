import { describe, expect, it } from 'vitest'
import { apiSnippets, detectTarget, isTarget, mcpSnippet, tokenDefaults, usedSince, windowsNetUse, WINDOWS_SIZE_FIX } from './connect'

const URL_ = 'https://drive.pock.example/mcp'
const TOKEN = 'odt_abc123'

describe('connect', () => {
  it('starts from the computer the page is open on', () => {
    expect(detectTarget('Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit')).toBe('mac')
    expect(detectTarget('Mozilla/5.0 (Windows NT 10.0; Win64; x64)')).toBe('windows')
    expect(detectTarget('Mozilla/5.0 (X11; Linux x86_64)')).toBe('mcp')
    expect(isTarget('windows')).toBe(true)
    expect(isTarget('linux')).toBe(false)
    expect(isTarget(null)).toBe(false)
  })

  it('gives disks write access and agents read only by default', () => {
    expect(tokenDefaults('mac').readOnly).toBe(false)
    expect(tokenDefaults('windows').readOnly).toBe(false)
    expect(tokenDefaults('mcp').readOnly).toBe(true)
    expect(tokenDefaults('api').readOnly).toBe(true)
  })

  it('writes each MCP client’s configuration', () => {
    expect(mcpSnippet('claude-code', URL_, TOKEN)).toBe(
      'claude mcp add --transport http pock-drive https://drive.pock.example/mcp --header "Authorization: Bearer odt_abc123"',
    )
    const desktop = JSON.parse(mcpSnippet('claude-desktop', URL_, TOKEN))
    expect(desktop.mcpServers['pock-drive']).toEqual({
      command: 'npx',
      args: ['-y', 'mcp-remote', URL_, '--header', 'Authorization:${AUTH_HEADER}'],
      env: { AUTH_HEADER: 'Bearer odt_abc123' },
    })
    // No spaces inside args: npx on Windows splits them.
    for (const a of desktop.mcpServers['pock-drive'].args) expect(a).not.toMatch(/\s/)
    expect(JSON.parse(mcpSnippet('cursor', URL_, TOKEN))).toEqual({
      mcpServers: { 'pock-drive': { url: URL_, headers: { Authorization: 'Bearer odt_abc123' } } },
    })
    expect(JSON.parse(mcpSnippet('vscode', URL_, TOKEN))).toEqual({
      servers: { 'pock-drive': { type: 'http', url: URL_, headers: { Authorization: 'Bearer odt_abc123' } } },
    })
    expect(mcpSnippet('other', URL_, TOKEN)).toContain('Authorization: Bearer odt_abc123')
  })

  it('maps a Windows drive letter and lifts the 50 MB limit', () => {
    expect(windowsNetUse('https://drive.pock.example/dav', TOKEN)).toBe('net use W: https://drive.pock.example/dav /user:pock "odt_abc123" /persistent:yes')
    expect(WINDOWS_SIZE_FIX).toContain('FileSizeLimitInBytes /t REG_DWORD /d 4294967295')
    expect(WINDOWS_SIZE_FIX).toContain('net start webclient')
  })

  it('keeps the token out of API examples’ commands', () => {
    const s = apiSnippets('https://drive.pock.example', TOKEN)
    expect(s.shell.split('\n')[0]).toBe('export POCK_DRIVE_TOKEN="odt_abc123"')
    expect(s.shell.split('\n').slice(1).join('\n')).not.toContain(TOKEN)
    expect(s.shell).toContain('https://drive.pock.example/api/v1/search')
    expect(s.python).not.toContain(TOKEN)
  })

  it('counts a token as connected once it has been used', () => {
    const created = '2026-10-27T03:00:00Z'
    expect(usedSince(null, created)).toBe(false)
    expect(usedSince('2026-10-27T02:59:59Z', created)).toBe(false)
    expect(usedSince('2026-10-27T03:00:05Z', created)).toBe(true)
  })
})
