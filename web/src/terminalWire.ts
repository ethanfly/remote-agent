export function terminalEndpoint(location: Pick<Location, 'protocol' | 'host'>, device: string) {
  const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
  return protocol + '//' + location.host + '/api/v1/devices/' + encodeURIComponent(device) + '/terminal'
}

// Keycap strip order: frequently used control keys first, arrows, Enter, editing shortcuts.
export const shortcuts: Record<string, string> = {
  Esc: '\x1b',
  Tab: '\t',
  'Ctrl+C': '\x03',
  'Ctrl+D': '\x04',
  'Ctrl+Z': '\x1a',
  'Ctrl+L': '\x0c',
  '←': '\x1b[D',
  '↑': '\x1b[A',
  '↓': '\x1b[B',
  '→': '\x1b[C',
  '回车': '\r',
  'Ctrl+A': '\x01',
  'Ctrl+E': '\x05',
  'Ctrl+U': '\x15',
}

export function terminalCursor(previous: number, next: number) {
  if (!Number.isSafeInteger(next) || next < 1) throw new Error('终端序号无效')
  if (next <= previous) return 'duplicate'
  return next === previous + 1 ? 'append' : 'gap'
}

export function terminalSize(width: number, height: number, charWidth: number, charHeight: number) {
  return {
    Cols: Math.min(500, Math.max(2, Math.floor((width - 16) / charWidth))),
    Rows: Math.min(250, Math.max(2, Math.floor(height / charHeight))),
  }
}

export const terminalTheme = {
  background: '#141413',
  foreground: '#f2f1ed',
  cursor: '#f0642b',
  cursorAccent: '#141413',
  selectionBackground: 'rgba(240, 100, 43, 0.30)',
  black: '#1c1c1a',
  red: '#ff7b72',
  green: '#7ee787',
  yellow: '#f2cc60',
  blue: '#79c0ff',
  magenta: '#d2a8ff',
  cyan: '#56d4dd',
  white: '#e6e3dc',
  brightBlack: '#7d7a72',
  brightRed: '#ffa198',
  brightGreen: '#a4f0a8',
  brightYellow: '#f8d675',
  brightBlue: '#a5d6ff',
  brightMagenta: '#e2c5ff',
  brightCyan: '#8ae8f0',
  brightWhite: '#ffffff',
}

export type TerminalTone = 'live' | 'busy' | 'down'
