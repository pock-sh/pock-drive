import type { ReactNode } from 'react'
import { Icon, type IconName } from '../components/Icon'

/**
 * A viewer's explanation when it can't show something: what happened, why,
 * and what to do next (never "something went wrong").
 */
export function ViewerProblem({ title, children, actions, icon = 'info', tone = 'neutral' }: { title: string; children?: ReactNode; actions?: ReactNode; icon?: IconName; tone?: 'neutral' | 'warn' }) {
  return (
    <div className={`viewer-problem ${tone === 'warn' ? 'is-warn' : ''}`} role={tone === 'warn' ? 'alert' : 'status'}>
      <Icon name={icon} size={18} />
      <div>
        <strong>{title}</strong>
        {children && <p>{children}</p>}
        {actions && <div className="viewer-problem-actions">{actions}</div>}
      </div>
    </div>
  )
}
