import { ImageViewer } from '../builtin/media'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.image',
  label: 'Image',
  icon: 'image',
  match: { test: isBuiltin('image') },
  priority: 100,
  component: ImageViewer,
})
