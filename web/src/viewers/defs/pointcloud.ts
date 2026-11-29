import { PointCloudViewer } from '../builtin/media'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.pointcloud',
  label: 'Point cloud',
  icon: 'cube',
  match: { test: isBuiltin('pointcloud') },
  priority: 200,
  component: PointCloudViewer,
})
