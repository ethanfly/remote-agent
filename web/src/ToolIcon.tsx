import {
  IconCamera,
  IconExternal,
  IconFile,
  IconFolder,
  IconFolderPlus,
  IconGrid,
  IconKey,
  IconMouse,
  IconPencil,
  IconPlug,
  IconSearch,
  IconTerminal,
  IconTrash,
} from './Icons'
import type { ToolIconName } from './toolDisplay'

/** Small line icon for a tool card, chosen by toolDisplay's icon hint. */
export function ToolIcon({ name, size = 14 }: { name: ToolIconName; size?: number }) {
  switch (name) {
    case 'browser':
      return <IconExternal size={size} />
    case 'mouse':
      return <IconMouse size={size} />
    case 'key':
      return <IconKey size={size} />
    case 'search':
      return <IconSearch size={size} />
    case 'plug':
      return <IconPlug size={size} />
    case 'camera':
      return <IconCamera size={size} />
    case 'file':
      return <IconFile size={size} />
    case 'edit':
      return <IconPencil size={size} />
    case 'folder':
      return <IconFolder size={size} />
    case 'folder-plus':
      return <IconFolderPlus size={size} />
    case 'trash':
      return <IconTrash size={size} />
    case 'grid':
      return <IconGrid size={size} />
    case 'terminal':
    default:
      return <IconTerminal size={size} />
  }
}
