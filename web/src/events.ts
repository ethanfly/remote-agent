// Each connection owns its cursor, retries and browser lifecycle listeners.
export function connectEvents(path: string, status: (value: string) => void = () => {}) {
  const handlers = new Map<string, (event: MessageEvent) => void>()
  let source: EventSource | undefined
  let cursor = ''
  let retry = 0
  let delay = 500
  const stop = () => {
    clearTimeout(retry)
    source?.close()
    source = undefined
  }
  const start = () => {
    stop()
    if (document.hidden || !navigator.onLine) {
      status(document.hidden ? '后台暂停' : '网络离线')
      return
    }
    status(cursor ? '正在恢复' : '连接中')
    const stream = new EventSource(path + '?after=' + encodeURIComponent(cursor), { withCredentials: true })
    source = stream
    stream.onopen = () => {
      if (source !== stream) return
      delay = 500
      status('已连接')
    }
    stream.onerror = () => {
      if (source !== stream) return
      stop()
      status('等待重连')
      retry = window.setTimeout(start, delay)
      delay = Math.min(delay * 2, 10000)
    }
    handlers.forEach((handler, kind) => stream.addEventListener(kind, event => {
      const frame = event as MessageEvent
      if (source !== stream || (frame.lastEventId && cursor === frame.lastEventId)) return
      handler(frame)
      if (frame.lastEventId) cursor = frame.lastEventId
    }))
  }
  document.addEventListener('visibilitychange', start)
  window.addEventListener('online', start)
  window.addEventListener('offline', start)
  retry = window.setTimeout(start, 0)
  return {
    addEventListener(kind: string, handler: (event: MessageEvent) => void) { handlers.set(kind, handler) },
    close() {
      stop()
      document.removeEventListener('visibilitychange', start)
      window.removeEventListener('online', start)
      window.removeEventListener('offline', start)
    },
  }
}
