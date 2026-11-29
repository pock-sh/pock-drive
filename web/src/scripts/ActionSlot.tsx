import { Fragment, useId, useState, type ReactNode } from 'react'
import { scriptName, type NodeAction } from '../api/scripts'
import type { DriveNode } from '../api/types'
import { Icon, type IconName } from '../components/Icon'
import { MenuButton, type MenuItem } from '../components/Menu'
import { inPlacement, useNodeActions } from './useNodeActions'
import { RunModal } from './RunModal'
import './scripts.css'

// Where scripts' actions appear (spec S-21, D11): the toolbar, the "New"
// entries of the folder menu, the folder menu and a row's menu, each with the
// script's label and icon and marked as coming from a script. Nothing appears
// when scripts are off, when they are stopped, or when no script admits the
// person here.

const KNOWN_ICONS = new Set(
  'folder file search plus upload download trash restore share link tag filter bot lock users user clock inbox drive shield key activity check arrow-right list grid columns board group panel pencil move folder-plus copy eye globe image play cube ruler archive sheet slides code doc text stats map place pin history refresh external'.split(
    ' ',
  ),
)

/** The script's icon when the app has it, else the script mark. */
export function actionIcon(a: Pick<NodeAction, 'icon'>): IconName {
  return a.icon && KNOWN_ICONS.has(a.icon) ? a.icon : 'code'
}

export function fromScript(a: NodeAction): string {
  return `From the script “${scriptName(a.script, a.title ?? 'a script')}”`
}

function canRun(a: NodeAction) {
  return a.can_run !== false
}

/** Toolbar buttons beyond this go into one "More actions" menu, so the toolbar keeps its shape. */
const TOOLBAR_MAX = 2

export function ActionSlot({ actions, onRun }: { actions: NodeAction[]; onRun: (a: NodeAction) => void }) {
  const uid = useId()
  if (actions.length === 0) return null
  const shown = actions.slice(0, TOOLBAR_MAX)
  const more = actions.slice(TOOLBAR_MAX)
  return (
    <span className="sv-slot">
      {shown.map((a, i) => (
        <Fragment key={`${a.binding_id}/${a.action}`}>
          <button
            type="button"
            className="btn btn-secondary btn-m sv-action"
            onClick={() => onRun(a)}
            disabled={!canRun(a)}
            title={canRun(a) ? fromScript(a) : `${fromScript(a)}. You can’t run it here.`}
            aria-describedby={`${uid}-${i}`}
          >
            <Icon name={actionIcon(a)} size={17} />
            <span>{a.label}</span>
            <span className="sv-mark" aria-hidden="true">
              <Icon name="code" size={11} strokeWidth={2} />
            </span>
          </button>
          {/* Outside the button: the description, not part of its name. */}
          <span className="sr-only" id={`${uid}-${i}`}>
            {fromScript(a)}
          </span>
        </Fragment>
      ))}
      {more.length > 0 && (
        <MenuButton label="More actions from scripts" items={more.map((a) => menuItem(a, () => onRun(a)))}>
          <Icon name="code" size={17} />
          <span>More</span>
        </MenuButton>
      )}
    </span>
  )
}

function menuItem(a: NodeAction, run: () => void): MenuItem {
  return {
    label: a.label,
    icon: actionIcon(a),
    onSelect: run,
    disabled: !canRun(a),
    // The marker: menus show it where a shortcut would go, quietly, and it is read out with the label.
    shortcut: 'Script',
    hint: canRun(a) ? fromScript(a) : `${fromScript(a)}. You can’t run it here.`,
  }
}

/**
 * Everything NodeBrowser needs, from one hook: the toolbar slot, menu entries
 * and the run dialog. `folder` is the open folder (null outside a folder);
 * `menuNode` is the row whose menu is open, if any.
 */
export function useScriptActions(folder: DriveNode | null | undefined, menuNode: DriveNode | null | undefined) {
  const [running, setRunning] = useState<{ node: { id: string; name: string }; action: NodeAction } | null>(null)
  const inFolder = !!folder && !folder.generated
  const here = useNodeActions(folder?.id, inFolder)
  const row = useNodeActions(menuNode?.id, inFolder && !!menuNode)
  const start = (node: DriveNode) => (a: NodeAction) => setRunning({ node: { id: node.id, name: node.name || 'Drive' }, action: a })

  const items = (list: NodeAction[], node: DriveNode | null | undefined, lead: boolean): MenuItem[] => {
    if (!node || list.length === 0) return []
    const out = list.map((a) => menuItem(a, () => start(node)(a)))
    return lead ? ['separator', ...out] : out
  }

  const toolbar: ReactNode = inFolder && folder ? <ActionSlot actions={inPlacement(here.actions, 'toolbar')} onRun={start(folder)} /> : null
  const modal: ReactNode = running ? <RunModal nodeId={running.node.id} nodeName={running.node.name} action={running.action} onClose={() => setRunning(null)} /> : null

  return {
    toolbar,
    /** "New" entries, beside New folder and Upload in the folder menu. */
    newItems: inFolder ? items(inPlacement(here.actions, 'new_menu'), folder, false) : [],
    /** The folder menu's own entries, after a separator. */
    folderItems: inFolder ? items(inPlacement(here.actions, 'folder_menu'), folder, true) : [],
    /** A row's entries: only for the row whose menu is open (its own gate). */
    rowItems: (node: DriveNode): MenuItem[] => (inFolder && menuNode && node.id === menuNode.id ? items(inPlacement(row.actions, 'item_menu'), node, true) : []),
    modal,
  }
}
