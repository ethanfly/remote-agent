export function terminalEndpoint(location: Pick<Location, 'protocol' | 'host'>, device: string) {
  const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
  return protocol + '//' + location.host + '/api/v1/devices/' + encodeURIComponent(device) + '/terminal'
}

export const shortcuts = {
  'Ctrl+C': '\x03', Tab: '\t', Esc: '\x1b', '↑': '\x1b[A', '↓': '\x1b[B', '←': '\x1b[D', '→': '\x1b[C', '回车': '\r',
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
