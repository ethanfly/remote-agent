import { connectEvents } from './events.ts'
import type { NativeEvent } from './nativeSession'

// Keep one SSE connection for all running native tabs. Opening one per tab can
// exhaust an HTTP/1.1 origin's connection pool, blocking even the stop request.
const listeners = new Set<(event: NativeEvent) => void>()
let stream: ReturnType<typeof connectEvents> | undefined
let connected = false

export function subscribeNative(listener: (event: NativeEvent) => void) {
  listeners.add(listener)
  if (!stream) {
    stream = connectEvents('/api/v1/events', status => { connected = status === '已连接' })
    stream.addEventListener('native_chat', frame => {
      let event: NativeEvent
      try { event = JSON.parse(frame.data) } catch { return }
      if (event?.state) listeners.forEach(notify => notify(event))
    })
  }
  return {
    get connected() { return connected },
    close() {
      listeners.delete(listener)
      if (!listeners.size) {
        stream?.close()
        stream = undefined
        connected = false
      }
    },
  }
}
