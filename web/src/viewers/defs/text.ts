import { TextViewer } from '../builtin/text'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.text',
  label: 'Text',
  icon: 'text',
  match: { test: isBuiltin('text') },
  priority: 100,
  component: TextViewer,
})
