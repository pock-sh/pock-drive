import { ExtractedViewer } from '../builtin/extracted'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.extracted',
  label: 'Extracted text',
  icon: 'text',
  match: { test: isBuiltin('extracted') },
  priority: 10,
  small: 'picture',
  component: ExtractedViewer,
})
