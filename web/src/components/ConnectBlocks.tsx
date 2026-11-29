// What the connect wizard and the tokens page show to copy: one value, a
// block of code, and an MCP client's configuration with how to add it.

import { useState, type ReactNode } from 'react'
import { MCP_CLIENTS, mcpSnippet, type McpClient } from '../lib/connect'
import { copyText } from '../lib/keys'
import { toast } from './Toast'
import { Button, Segmented } from './ui'

export async function copy(text: string, what: string) {
  toast((await copyText(text)) ? `${what} copied` : 'Couldn’t copy')
}

export function CopyField({ value, what, secret }: { value: string; what: string; secret?: boolean }) {
  return (
    <div className={`copy-field ${secret ? 'is-secret' : ''}`}>
      <code>{value}</code>
      <Button size="s" icon="copy" onClick={() => void copy(value, what)}>
        Copy
      </Button>
    </div>
  )
}

export function CodeBlock({ code, what }: { code: string; what: string }) {
  return (
    <div className="code-block">
      <pre>{code}</pre>
      <Button size="s" icon="copy" onClick={() => void copy(code, what)}>
        Copy
      </Button>
    </div>
  )
}

const MCP_HOW: Record<McpClient, ReactNode> = {
  'claude-code': (
    <>
      Run this in a terminal. Add <code>--scope user</code> to use it in every project.
    </>
  ),
  'claude-desktop': (
    <>
      In Claude Desktop open <strong>Settings → Developer → Edit Config</strong> and add this to <code>claude_desktop_config.json</code> (merge it into{' '}
      <code>mcpServers</code> if you already have one). Then quit and reopen Claude Desktop. It needs Node.js installed. The{' '}
      <strong>Connectors</strong> screen won’t work here: it only adds servers that sign in with OAuth, and the drive uses this key instead.
    </>
  ),
  cursor: (
    <>
      Add this to <code>~/.cursor/mcp.json</code> for every project, or <code>.cursor/mcp.json</code> for one.
    </>
  ),
  vscode: (
    <>
      Add this to <code>.vscode/mcp.json</code> in your workspace, then start the server from the file or the MCP view.
    </>
  ),
  other: <>Any client that supports MCP over Streamable HTTP with a custom header:</>,
}

/** Pick an assistant, see where its configuration goes, copy it. */
export function McpClientSnippet({ url, token, server, headers }: { url: string; token: string; server?: string; headers?: Record<string, string> }) {
  const [client, setClient] = useState<McpClient>('claude-code')
  const snippet = mcpSnippet(client, url, token, { server, headers })
  return (
    <>
      <Segmented label="Assistant" value={client} onChange={setClient} options={MCP_CLIENTS.map((c) => ({ value: c.id, label: c.label }))} />
      <p className="field-hint connect-how">{MCP_HOW[client]}</p>
      <CodeBlock code={snippet} what={client === 'claude-code' ? 'Command' : 'Configuration'} />
    </>
  )
}
