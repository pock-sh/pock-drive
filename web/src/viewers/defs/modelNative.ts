import { viewsNatively } from '../../lib/viewer'
import { NativeModelViewer } from '../builtin/nativeModel'
import { defineViewer } from '../types'
import { builtinKind } from './builtinKind'

export default defineViewer({
  id: 'drive.model.native',
  label: '3D model',
  icon: 'cube',
  match: { test: (f) => builtinKind(f) === 'model' && viewsNatively(f.name) },
  priority: 200,
  small: 'picture',
  component: NativeModelViewer,
})
