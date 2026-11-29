import { isDatabaseFile } from '../../lib/database'
import { projectState } from '../project/state'
import { defineViewer } from '../types'

/**
 * A project database (the SQLite file whose application id is OPRJ) opens as
 * the project page; "Database" next to it opens the tables. Any other SQLite
 * file keeps the database viewer. The page reads the file through the
 * databases API, so it needs that feature and a drive file.
 */
export default defineViewer({
  id: 'drive.project',
  label: 'Project',
  icon: 'stats',
  match: {
    test: (f) => f.kind === 'file' && isDatabaseFile(f.name, f.rawMime),
    signature: { format: 'sqlite', app: 'OPRJ' },
  },
  priority: 300,
  surfaces: ['drive'],
  small: 'skip',
  capabilities: { needs: 'databases', fullStage: true },
  state: projectState,
  load: () => import('../project/ProjectViewer'),
})
