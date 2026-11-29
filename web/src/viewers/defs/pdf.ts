import { PdfViewer } from '../builtin/pdf'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.pdf',
  label: 'PDF',
  icon: 'doc',
  match: { test: isBuiltin('pdf') },
  priority: 100,
  component: PdfViewer,
})
