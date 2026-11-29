import DatabasePreview from '../../components/DatabasePreview'
import type { ViewerProps } from '../types'

/** SQLite files as a database (docs/databases.md, "In the web app"): its own chunk. */
export default function DatabaseViewer({ node, features }: ViewerProps) {
  if (!node || !features.databases) return null
  return <DatabasePreview key={node.id} node={node} maxBytes={features.databases.max_bytes} />
}
