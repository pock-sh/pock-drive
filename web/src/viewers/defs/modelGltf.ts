import { viewsNatively } from '../../lib/viewer'
import { GltfModelViewer } from '../builtin/media'
import { defineViewer } from '../types'
import { builtinKind } from './builtinKind'

export default defineViewer({
  id: 'drive.model.gltf',
  label: '3D model',
  icon: 'cube',
  match: { test: (f) => builtinKind(f) === 'model' && !viewsNatively(f.name) },
  priority: 200,
  small: 'picture',
  component: GltfModelViewer,
})
