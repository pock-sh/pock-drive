import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.database',
  label: 'Database',
  icon: 'sheet',
  match: { test: isBuiltin('database') },
  priority: 200,
  surfaces: ['drive'],
  small: 'skip',
  capabilities: { needs: 'databases', fullStage: true },
  load: () => import('../builtin/database'),
})
