import { MarkdownViewer } from '../builtin/text'
import { defineViewer } from '../types'
import { isBuiltin } from './builtinKind'

export default defineViewer({
  id: 'drive.markdown',
  label: 'Markdown',
  icon: 'doc',
  match: { test: isBuiltin('markdown') },
  priority: 200,
  component: MarkdownViewer,
})
