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
export function moveGate(){
  let last=-Infinity, busy=false
  return async (now:number,send:()=>Promise<void>)=>{
    if(busy || now-last<100)return
    last=now
    busy=true
    try{await send()}finally{busy=false}
  }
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
