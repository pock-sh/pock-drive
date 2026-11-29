import { Suspense } from 'react'
import { lazyPage } from '../lib/build'
import type { TagBoardProps } from './TagBoard'
import { Spinner } from './ui'

// The board is split off the main bundle: most visits never group a list,
// let alone open it as a board.
const Board = lazyPage(() => import('./TagBoard').then((m) => ({ default: m.TagBoard })))

export function LazyTagBoard(props: TagBoardProps) {
  return (
    <Suspense
      fallback={
        <div className="page-center">
          <Spinner size={20} label="Loading the board" />
        </div>
      }
    >
      <Board {...props} />
    </Suspense>
  )
}
