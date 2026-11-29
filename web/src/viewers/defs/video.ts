import { VideoViewer } from '../builtin/video'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.video',
  label: 'Video',
  icon: 'play',
  match: { test: isBuiltin('video') },
  priority: 100,
  component: VideoViewer,
})
