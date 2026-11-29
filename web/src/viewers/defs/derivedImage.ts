import { DerivedImageViewer } from '../builtin/media'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.derived-image',
  label: 'Picture',
  icon: 'image',
  match: { test: isBuiltin('derived-image') },
  priority: 200,
  component: DerivedImageViewer,
})
