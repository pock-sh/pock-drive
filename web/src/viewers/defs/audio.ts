import { AudioViewer } from '../builtin/media'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.audio',
  label: 'Audio',
  icon: 'music',
  match: { test: isBuiltin('audio') },
  priority: 100,
  component: AudioViewer,
})
