import type { ViewerStateCodec } from '../types'

/** What the project page has selected, kept in the link: #floor=<id> or #space=<id>. */
export interface ProjectViewState {
  floor: string | null
  space: string | null
}

const MAX_ID = 200

export const projectState: ViewerStateCodec<ProjectViewState> = {
  parse(fragment) {
    const out: ProjectViewState = { floor: null, space: null }
    if (!fragment) return out
    let p: URLSearchParams
    try {
      p = new URLSearchParams(fragment.replace(/^#/, ''))
    } catch {
      return out
    }
    const take = (k: string) => {
      const v = p.get(k)
      return v && v.length <= MAX_ID ? v : null
    }
    out.floor = take('floor')
    out.space = take('space')
    return out
  },
  serialize(s) {
    const p = new URLSearchParams()
    if (s.floor) p.set('floor', s.floor)
    if (s.space) p.set('space', s.space)
    return p.toString()
  },
}
