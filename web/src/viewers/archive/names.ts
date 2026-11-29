// Entry names in a zip are untrusted bytes. These turn them into text that is
// safe to show and safe to save under: decoding (UTF-8 or the legacy IBM code
// page 437), display escaping (control and bidi characters, absurd lengths)
// and a download file name. A name is never used as a URL or a path.

// IBM PC code page 437, bytes 0x80-0xFF (what DOS and old Windows tools wrote without the UTF-8 flag).
const CP437_HIGH =
  'ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■ '

const utf8Strict = new TextDecoder('utf-8', { fatal: true })
const utf8Loose = new TextDecoder('utf-8')

export function decodeCp437(b: Uint8Array): string {
  let s = ''
  for (const c of b) s += c < 0x80 ? String.fromCharCode(c) : CP437_HIGH[c - 0x80]
  return s
}

/**
 * A name or comment as text. With the UTF-8 flag: UTF-8 (bad sequences become
 * U+FFFD). Without it: plain ASCII as is; valid UTF-8 as UTF-8 (many tools
 * write UTF-8 and forget the flag); anything else as code page 437.
 */
export function decodeZipText(b: Uint8Array, utf8Flag: boolean): string {
  if (utf8Flag) return utf8Loose.decode(b)
  let ascii = true
  for (const c of b) {
    if (c >= 0x80) {
      ascii = false
      break
    }
  }
  if (ascii) return utf8Loose.decode(b)
  try {
    return utf8Strict.decode(b)
  } catch {
    return decodeCp437(b)
  }
}

// C0 and C1 controls, DEL, and the characters that reorder text (a name like "gpj.exe" shown as "exe.jpg").
const hex = (n: number) => '\\u' + n.toString(16).padStart(4, '0')
// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f]/g
// Built from code points: these characters must not appear literally in the source.
const INVISIBLE = new RegExp(
  `[${[[0x80, 0x9f], [0x61c, 0x61c], [0x200b, 0x200f], [0x2028, 0x202e], [0x2060, 0x2069], [0xfeff, 0xfeff], [0xfff9, 0xfffb]]
    .map(([a, b]) => `${hex(a!)}-${hex(b!)}`)
    .join('')}]`,
  'g',
)

export const SEGMENT_SHOW_MAX = 160

/** One name segment as shown: controls as visible symbols, bidi and invisible marks as �, very long names shortened in the middle. */
export function visibleName(s: string): string {
  let out = s.replace(CONTROL, (c) => String.fromCharCode(c === '\u007f' ? 0x2421 : 0x2400 + c.charCodeAt(0))).replace(INVISIBLE, '�')
  if (out.length > SEGMENT_SHOW_MAX) out = `${out.slice(0, 100)}…${out.slice(-40)}`
  return out
}

/** Free text from an archive (its comment) as shown: line breaks and tabs kept, other controls visible, capped. */
export function visibleText(s: string, max = 4000): string {
  const capped = s.length > max ? `${s.slice(0, max)}…` : s
  return capped.split(/\r\n|\r|\n/).map((line) => line.split('\t').map((part) => part.replace(CONTROL, (c) => String.fromCharCode(c === '\u007f' ? 0x2421 : 0x2400 + c.charCodeAt(0))).replace(INVISIBLE, '�')).join('\t')).join('\n')
}

export interface SplitName {
  /** Path segments for the tree: separators are / and \, empty and "." segments dropped. */
  segments: string[]
  isDir: boolean
  /** Why the name is suspicious, for a badge: "..", an absolute path or drive letter, backslashes. */
  unsafe: string | null
}

/** A stored name split into folders, with what is wrong with it. */
export function splitEntryName(name: string): SplitName {
  const isDir = /[/\\]$/.test(name)
  const reasons: string[] = []
  if (/^[/\\]/.test(name)) reasons.push('absolute path')
  if (/^[a-zA-Z]:/.test(name)) reasons.push('drive letter')
  if (name.includes('\\')) reasons.push('backslashes')
  const segments = name.split(/[/\\]/).filter((s) => s !== '' && s !== '.')
  if (segments.includes('..')) reasons.push('“..” in the path')
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(name)) reasons.push('control characters')
  return { segments, isDir, unsafe: reasons.length ? reasons.join(', ') : null }
}

const RESERVED = /^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$/i

/** A file name to save an entry under: its last segment only, with nothing a file system or a shell could trip on. */
export function safeDownloadName(segments: readonly string[], fallback = 'download'): string {
  let base = segments[segments.length - 1] ?? ''
  // eslint-disable-next-line no-control-regex
  base = base.replace(/[\u0000-\u001f\u007f]/g, '').replace(INVISIBLE, '')
  base = base.replace(/[/\\:*?"<>|]/g, '_')
  base = base.replace(/^[\s.]+|[\s.]+$/g, '')
  if (base === '' || base === '..') base = fallback
  if (RESERVED.test(base)) base = `_${base}`
  if (base.length > 180) {
    const dot = base.lastIndexOf('.')
    const ext = dot > 0 && base.length - dot <= 16 ? base.slice(dot) : ''
    base = base.slice(0, 180 - ext.length) + ext
  }
  return base
}
