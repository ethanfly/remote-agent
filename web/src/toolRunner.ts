import { api } from './api'
import type { DeviceToolRunResult } from './types'

export const TERMINAL_CALL_STATUS = new Set(['succeeded', 'failed', 'denied', 'cancelled', 'timeout', 'expired'])

export function isTerminalStatus(status?: string): boolean {
  return Boolean(status && TERMINAL_CALL_STATUS.has(status))
}

export function newCallId(): string {
  const rand =
    typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID().replace(/-/g, '')
      : Math.random().toString(36).slice(2) + Date.now().toString(36)
  return `call_${rand.slice(0, 24)}`
}

const sleep = (ms: number) => new Promise<void>((resolve) => window.setTimeout(resolve, ms))

/**
 * Run a device tool and track live status (pending_approval / running) via
 * polling while the synchronous request runs. Supports cancellation by call_id.
 *
 * - wait !== false (default): resolves with full raw `output` (required for
 *   fs.read_base64 where audit output_text only stores a compact summary).
 * - wait === false: starts in background and polls until terminal state (robust
 *   for shell.exec batch jobs and long approval waits; avoids HTTP proxy timeouts).
 */
export async function runDeviceToolTracked(
  deviceId: string,
  tool: string,
  args: Record<string, unknown>,
  opts?: {
    signal?: AbortSignal
    onUpdate?: (r: DeviceToolRunResult) => void
    wait?: boolean
    timeoutMs?: number
  }
): Promise<DeviceToolRunResult> {
  const callId = newCallId()
  const useBackground = opts?.wait === false
  const deadline = Date.now() + (opts?.timeoutMs ?? 10 * 60 * 1000)
  const abortSignal = opts?.signal

  let cancelled = false
  const onAbort = () => {
    cancelled = true
    void api.cancelToolCall(callId).catch(() => {})
  }
  if (abortSignal) {
    if (abortSignal.aborted) {
      onAbort()
      throw new DOMException('已取消', 'AbortError')
    }
    abortSignal.addEventListener('abort', onAbort, { once: true })
  }

  const pollOnce = async (): Promise<DeviceToolRunResult | null> => {
    try {
      const r = await api.getToolCall(callId)
      opts?.onUpdate?.(r)
      return r
    } catch {
      return null
    }
  }

  try {
    if (useBackground) {
      await api.runDeviceTool(deviceId, { tool, args, call_id: callId, wait: false })
      let last: DeviceToolRunResult | null = { call_id: callId, status: 'queued' }
      while (!cancelled && Date.now() < deadline) {
        await sleep(1100)
        if (cancelled) break
        const r = await pollOnce()
        if (r) {
          last = r
          if (isTerminalStatus(r.status)) return r
        }
      }
      if (cancelled) {
        return (await pollOnce()) || { call_id: callId, status: 'cancelled', error_text: '已取消' }
      }
      return (await pollOnce()) || last || { call_id: callId, status: 'timeout', error_text: '轮询超时' }
    }

    // Synchronous wait:true with concurrent status polling for approval visibility.
    let polling = true
    const pollLoop = (async () => {
      while (polling && !cancelled) {
        await sleep(1200)
        if (!polling || cancelled) break
        await pollOnce()
      }
    })()

    try {
      const res = await api.runDeviceTool(deviceId, { tool, args, call_id: callId, wait: true })
      polling = false
      opts?.onUpdate?.(res)
      return res
    } catch (err) {
      polling = false
      if (cancelled) {
        return { call_id: callId, status: 'cancelled', error_text: '已取消' }
      }
      // Network drop on long-poll (e.g. reverse proxy read timeout): fall back to polling DB row.
      if (Date.now() < deadline) {
        while (!cancelled && Date.now() < deadline) {
          await sleep(1200)
          const r = await pollOnce()
          if (r && isTerminalStatus(r.status)) return r
        }
      }
      throw err
    } finally {
      polling = false
      await Promise.race([pollLoop, Promise.resolve()])
    }
  } finally {
    abortSignal?.removeEventListener('abort', onAbort)
  }
}

export function base64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

export function bytesToBase64(buf: ArrayBuffer | Uint8Array): Promise<string> {
  return new Promise((resolve, reject) => {
    const blob = new Blob([buf as BlobPart])
    const reader = new FileReader()
    reader.onload = () => {
      const s = String(reader.result || '')
      const idx = s.indexOf(',')
      resolve(idx >= 0 ? s.slice(idx + 1) : s)
    }
    reader.onerror = () => reject(reader.error || new Error('读取文件失败'))
    reader.readAsDataURL(blob)
  })
}

export function saveBlobDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

/** Join a directory path with a child name using the directory's own separator style. */
export function joinChildPath(dirRoot: string, childName: string): string {
  if (!dirRoot) return childName
  const isWin = dirRoot.includes('\\') || /^[A-Za-z]:/.test(dirRoot)
  const sep = isWin ? '\\' : '/'
  const trimmed = dirRoot.replace(/[\\/]+$/, '')
  // Keep drive root like "C:" -> "C:\" and "/" -> "/name"
  const base = trimmed === '' && /^[A-Za-z]:$/.test(dirRoot.slice(0, 2)) ? dirRoot.slice(0, 2) : trimmed
  if (base === '') return sep + childName
  return base + sep + childName
}
