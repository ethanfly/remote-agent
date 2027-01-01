import type { InputControlArgsPayload } from './types'

export function captureNeedsRetry(status:number, code:string|undefined, message:string){
  if(status===502 && /BitBlt.*Win32 6(?![0-9])/.test(message)) return 'desktop'
  if(status===403 || code==='screen_locked' || code==='screen_blocked' || code==='owner_only' ||
    (status===409 && /审批|approval|交互桌面|锁屏/.test(message))) return 'permission'
  return null
}

export function frameResume(){
  let pending: (()=>void) | undefined
  let paused=false
  return {
    pause(){paused=true; pending=undefined},
    allow(){paused=false},
    get paused(){return paused},
    request(active:AbortController|null, refresh:()=>void){
      if(paused)return
      if(active?.signal.aborted) pending=refresh
      else if(!active) refresh()
    },
    cancel(){pending=undefined},
    settled(){
      const refresh=pending
      pending=undefined
      refresh?.()
    },
  }
}

export function screenPoint(view:{width:number,height:number,origin_x?:number,origin_y?:number},
  rect:Pick<DOMRect,'left'|'top'|'width'|'height'>, clientX:number, clientY:number){
  if(rect.width<=0 || rect.height<=0 || view.width<1 || view.height<1)return null
  const rx=Math.min(1,Math.max(0,(clientX-rect.left)/rect.width))
  const ry=Math.min(1,Math.max(0,(clientY-rect.top)/rect.height))
  return {
    x:(view.origin_x || 0)+Math.round(rx*(view.width-1)),
    y:(view.origin_y || 0)+Math.round(ry*(view.height-1)),
  }
}

export function beginFrame(hidden:boolean,flight:{current:AbortController|null}){
  if(hidden || flight.current)return null
  flight.current=new AbortController()
  return flight.current
}

export function profile(mode:string,width:number,ms:number){
  if(mode==='hd') return {max_width:3840,quality:92}
  if(mode!=='auto') return {max_width:Number(mode),quality:80}
  return {max_width:Math.min(ms>1500?960:1920,Math.max(640,Math.ceil(width/160)*160)),quality:ms>1500?55:ms>800?70:82}
}
export function canControl(active:boolean,owner:string,user:string,expires:number){
  return active && !!user && owner===user && expires>Date.now()
}

const remoteKeys: Record<string, string> = {
  ' ': 'space', Enter: 'enter', Backspace: 'backspace', Tab: 'tab',
  Delete: 'delete', Insert: 'insert', Home: 'home', End: 'end',
  PageUp: 'pageup', PageDown: 'pagedown',
  ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right',
}

export function keyboardInput(e: Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'altKey' | 'metaKey' | 'shiftKey' | 'isComposing'>): InputControlArgsPayload | undefined {
  if (e.isComposing || e.key === 'Escape') return
  const named = Object.hasOwn(remoteKeys, e.key) ? remoteKeys[e.key] : /^F([1-9]|1[0-2])$/.test(e.key) ? e.key.toLowerCase() : ''
  if (!named && Array.from(e.key).length !== 1) return
  // Preserve Shift+Tab and Shift+arrows. For printable text the browser
  // has already applied Shift and the current keyboard layout.
  if (e.ctrlKey || e.altKey || e.metaKey || (e.shiftKey && named)) {
    const keys: string[] = []
    if (e.ctrlKey) keys.push('ctrl')
    if (e.altKey) keys.push('alt')
    if (e.metaKey) keys.push('win')
    if (e.shiftKey) keys.push('shift')
    keys.push(named || e.key.toLowerCase())
    return { action: 'hotkey', keys }
  }
  return named ? { action: 'key', key: named } : { action: 'type', text: e.key }
}

// One audited request at a time. Preserve discrete actions in order, replace
// only consecutive mouse positions, and never replay stale input after a stall.
export function inputQueue(
  dispatch: (args: InputControlArgsPayload, silent: boolean, signal: AbortSignal) => Promise<void>,
  failed: (reason: string) => void,
  moveInterval = 25,
) {
  type Item = {args: InputControlArgsPayload; silent: boolean; at: number}
  const pending: Item[] = []
  let active: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined
  let lastMove = -Infinity
  function clear() {
    pending.length = 0
    clearTimeout(timer)
    timer = undefined
    active?.abort()
  }
  async function drain() {
    if (active || !pending.length) return
    const now = performance.now()
    const {args, silent, at} = pending[0]
    if (now - at > 1200) {
      clear()
      failed('网络延迟过高，已清空未执行的键鼠指令')
      return
    }
    const wait = moveInterval - (now - lastMove)
    if (args.action === 'move' && pending.length === 1 && wait > 0) {
      timer ??= setTimeout(() => { timer = undefined; void drain() }, wait)
      return
    }
    clearTimeout(timer)
    timer = undefined
    if (args.action === 'move') lastMove = now
    pending.shift()
    active = new AbortController()
    try { await dispatch(args, silent, active.signal) }
    catch (err) {
      if (!active.signal.aborted) {
        pending.length = 0
        failed((err as Error).message)
      }
    } finally {
      active = undefined
      void drain()
    }
  }
  function push(args: InputControlArgsPayload, silent = false) {
    const tail = pending.at(-1)
    if (tail && args.action === 'move' && tail.args.action === 'move') {
      pending.pop()
    } else if (tail && args.action === 'wheel' && tail.args.action === 'wheel' &&
      Math.sign(args.delta!) === Math.sign(tail.args.delta!) && args.wheel_at_point === tail.args.wheel_at_point &&
      args.x === tail.args.x && args.y === tail.args.y) {
      tail.args = {...args, delta: Math.max(-12, Math.min(12, args.delta! + tail.args.delta!))}
      return
    } else if (tail?.silent && silent && args.action === 'type' && tail.args.action === 'type' &&
      args.text && tail.args.text && args.text.length + tail.args.text.length <= 128) {
      tail.args = {action: 'type', text: tail.args.text + args.text}
      return
    }
    if (pending.length >= 48) {
      pending.length = 0
      failed('键鼠指令积压，已清空未执行的指令')
      return
    }
    pending.push({args, silent, at: performance.now()})
    void drain()
  }
  return {push, clear}
}
export async function drawFrame(canvas:HTMLCanvasElement,url:string,base:string,signal:AbortSignal,expected?:string){
  const response=await fetch(url+'&delta=1',{signal,cache:'no-store',headers:{'X-Frame-Base':base}})
  signal.throwIfAborted()
  const id=response.headers.get('X-Frame-ID')||''
  if(!response.ok)throw Error('无法读取屏幕帧 '+response.status)
  if(expected && expected!==id)throw Error('画面已被替换，请刷新')
  if(response.status===204){
    if(!base || id!==base)throw Error('基帧失效')
    return {id,bytes:0,kind:'复用'}
  }
  const offset=response.headers.get('X-Frame-Offset')
  if(offset!==null && (!base || !id || !/^[0-9]+,[0-9]+$/.test(offset)))throw Error('局部帧信息无效')
  const blob=await response.blob()
  const bitmap=await createImageBitmap(blob)
  try{
    signal.throwIfAborted()
    const [x,y]=(offset||'0,0').split(',').map(Number)
    if(offset){
      if(!base || ![x,y].every(n=>Number.isInteger(n)&&n>=0) || x+bitmap.width>canvas.width || y+bitmap.height>canvas.height)throw Error('局部帧越界')
    }else{
      canvas.width=bitmap.width
      canvas.height=bitmap.height
    }
    canvas.getContext('2d')!.drawImage(bitmap,x,y)
    return {id,bytes:blob.size,kind:offset?'局部':'整帧'}
  }finally{bitmap.close()}
}
export async function transfer(file:File,signal:AbortSignal,write:(data:ArrayBuffer,append:boolean)=>Promise<void>){
  const chunk=768*1024
  if(file.size>32*1024*1024 || /[\\/:%$]/.test(file.name) || ['.','..'].includes(file.name))throw Error('文件名无效或超过 32 MiB')
  for(let start=0;start<Math.max(1,file.size);start+=chunk){
    signal.throwIfAborted()
    const data=await file.slice(start,start+chunk).arrayBuffer()
    signal.throwIfAborted()
    await write(data,start>0)
  }
}
