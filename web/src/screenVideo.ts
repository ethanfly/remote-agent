export type VideoInfo = {
  width: number; height: number; origin_x: number; origin_y: number
  out_width: number; out_height: number; monitor: number; monitors: number
}

export type VideoStats = { received: number; decoded: number; painted: number; mbps: number }

type Options = {
  device: string; grant: number; monitor: number; width: number
  canvas: HTMLCanvasElement
  allowed: () => boolean
  ready: (info: VideoInfo) => void
  stats: (s: VideoStats) => void
  ended: (message: string) => void
}

export function videoEndpoint(location: Pick<Location, 'protocol' | 'host'>, device: string, grant: number, monitor: number, width: number) {
  const scheme = location.protocol === 'https:' ? 'wss' : 'ws'
  return `${scheme}://${location.host}/api/v1/devices/${encodeURIComponent(device)}/screen-video?grant=${grant}&monitor=${monitor}&width=${width}`
}

export function videoSupported() {
  return window.isSecureContext && typeof VideoDecoder === 'function' && typeof EncodedVideoChunk === 'function'
}

export function videoInfo(raw: string, monitor: number, width: number): VideoInfo {
  const v = JSON.parse(raw) as VideoInfo
  if (!v || ![v.width, v.height, v.origin_x, v.origin_y, v.out_width, v.out_height, v.monitors].every(Number.isInteger) ||
    v.monitor !== monitor || v.monitors < 1 || v.monitors > 64 || v.monitors < monitor ||
    v.width > 65536 || v.height > 65536 || Math.abs(v.origin_x) > 65536 || Math.abs(v.origin_y) > 65536 ||
    v.out_width < 64 || v.out_height < 64 || (v.out_width | v.out_height) % 2 ||
    v.out_width > Math.min(width, v.width) || v.out_height > Math.min(width * 9 / 16, v.height)) {
    throw Error('视频尺寸或显示器不匹配')
  }
  return v
}

// Derive the profile, constraints and level from SPS. Media Foundation writes
// Annex B (3- or 4-byte start codes), so WebCodecs needs no avcC description.
export function accessUnit(data: Uint8Array) {
  let codec = '', pps = false
  for (let i = 3; i < data.length; i++) {
    if (data[i-3] || data[i-2] || data[i-1] !== 1) continue
    const kind = data[i] & 31
    if (kind === 7 && i + 3 < data.length) {
      codec = 'avc1.' + Array.from(data.subarray(i+1, i+4), n => n.toString(16).padStart(2, '0')).join('')
    }
    if (kind === 8) pps = true
    if (kind === 1 || kind === 5) return { key: kind === 5, codec, pps }
  }
  throw Error('未收到有效的 H.264 视频帧')
}

// One decoder and one pending draw per stream. Decode all reference frames,
// but at each vsync only draw the newest available picture.
export function startScreenVideo(o: Options) {
  const ctx = o.canvas.getContext('2d')
  if (!ctx || !videoSupported() || document.hidden || !o.allowed()) throw Error('请使用支持 WebCodecs 的 HTTPS 浏览器，并先激活控制授权')
  const ws = new WebSocket(videoEndpoint(window.location, o.device, o.grant, o.monitor, o.width))
  ws.binaryType = 'arraybuffer'
  let info: VideoInfo | undefined, decoder: VideoDecoder | undefined, latest: VideoFrame | undefined
  let closed = false, drawing = 0, shown = false, sequence = 0
  let received = 0, decoded = 0, painted = 0, bytes = 0, since = 0, lastPaint = performance.now()

  function finish(message = '') {
    if (closed) return
    closed = true
    window.clearInterval(watchdog)
    document.removeEventListener('visibilitychange', visibility)
    window.removeEventListener('pagehide', visibility)
    cancelAnimationFrame(drawing)
    latest?.close()
    if (decoder && decoder.state !== 'closed') decoder.close()
    ws.close()
    o.canvas.width = 0
    o.ended(message)
  }
  function visibility(e: Event) {
    if (document.hidden || e.type === 'pagehide') finish('页面已隐藏，实时视频已停止。返回后可重新开启。')
  }
  function active() {
    if (!closed && (document.hidden || !o.allowed())) finish('控制授权已变更或页面已隐藏，视频已停止。')
    return !closed
  }
  const watchdog = window.setInterval(() => {
    if (active() && performance.now() - lastPaint > (shown ? 4000 : 12000)) finish('视频连接超时，可切换到 720p 或使用截图。')
  }, 500)
  document.addEventListener('visibilitychange', visibility)
  window.addEventListener('pagehide', visibility)

  function draw() {
    drawing = 0
    if (!active() || !info || !latest) return
    const frame = latest
    latest = undefined
    try {
      if (!shown) {
        o.canvas.width = info.out_width
        o.canvas.height = info.out_height
      }
      ctx!.drawImage(frame, 0, 0, info.out_width, info.out_height)
      lastPaint = performance.now()
      if (!shown) {
        shown = true
        o.ready(info)
      }
      painted++
      const seconds = (lastPaint - since) / 1000
      if (seconds >= 2) {
        o.stats({received: received / seconds, decoded: decoded / seconds, painted: painted / seconds, mbps: bytes * 8 / seconds / 1e6})
        received = decoded = painted = bytes = 0
        since = lastPaint
      }
    } catch { finish('无法显示视频画面，请使用截图。') }
    finally { frame.close() }
  }

  function output(frame: VideoFrame) {
    if (!active() || !info || ws.readyState !== WebSocket.OPEN) { frame.close(); return }
    if (frame.displayWidth !== info.out_width || frame.displayHeight !== info.out_height) {
      frame.close()
      finish('显示尺寸已变化，请重新连接视频。')
      return
    }
    decoded++
    latest?.close()
    latest = frame
    if (!drawing) drawing = requestAnimationFrame(draw)
    ws.send('+')
  }

  ws.onmessage = ({data}) => {
    if (!active()) return
    try {
      if (!info && typeof data === 'string') {
        info = videoInfo(data, o.monitor, o.width)
        return
      }
      if (!info || !(data instanceof ArrayBuffer) || data.byteLength > 2 * 1024 * 1024) throw Error()
      const {key, codec, pps} = accessUnit(new Uint8Array(data))
      if (!decoder) {
        if (!key || !codec || !pps) throw Error()
        decoder = new VideoDecoder({output, error: () => finish('浏览器无法解码 H.264，请使用截图。')})
        decoder.configure({codec, codedWidth: info.out_width, codedHeight: info.out_height, optimizeForLatency: true})
        since = performance.now()
      }
      received++
      bytes += data.byteLength
      decoder.decode(new EncodedVideoChunk({type: key ? 'key' : 'delta', timestamp: ++sequence * 25000, data}))
    } catch { finish('视频格式或解码器不可用，可使用截图。') }
  }
  ws.onclose = () => finish('实时视频已断开，请检查授权、锁屏状态和设备连接。可手动刷新截图。')
  ws.onerror = () => finish('视频连接失败，请检查设备支持、控制授权及截屏策略。')
  return () => finish()
}
