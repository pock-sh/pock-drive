import { CsvViewer } from '../builtin/text'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.csv',
  label: 'Table',
  icon: 'sheet',
  match: { test: isBuiltin('csv') },
  priority: 200,
  component: CsvViewer,
})
