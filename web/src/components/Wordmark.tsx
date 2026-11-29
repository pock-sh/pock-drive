import { getBrand } from '../lib/brand'
import type { Config } from '../api/types'

export function Wordmark({ size = 'm', product = true, config }: { size?: 's' | 'm' | 'l'; product?: boolean; config?: Pick<Config, 'brand'> | null }) {
  const name = getBrand(config).name
  const parts = name.trim().split(/\s+/)
  const lead = parts.length > 1 ? parts.slice(0, -1).join(' ') : name
  const tail = parts.length > 1 ? parts[parts.length - 1] : ''
  return (
    <span className={`wordmark wordmark-${size}`}>
      <span className="wordmark-mark" aria-label={name}>{lead}</span>
      {product && tail && <span className="wordmark-drive">{tail}</span>}
    </span>
  )
}
