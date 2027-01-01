import test from 'node:test'
import assert from 'node:assert/strict'
import {profile,canControl,inputQueue,keyboardInput,drawFrame,transfer,frameResume,screenPoint,beginFrame,captureNeedsRetry} from './src/screenStream.ts'

test('desktop and authorization failures stop refresh until explicit retry',()=>{
  assert.equal(captureNeedsRetry(502,undefined,'设备截屏失败：BitBlt 失败（Win32 6）: The handle is invalid.'),'desktop')
  assert.equal(captureNeedsRetry(502,undefined,'BitBlt 失败（Win32 60）'),null)
  assert.equal(captureNeedsRetry(504,undefined,'截屏超时'),null)
  assert.equal(captureNeedsRetry(409,undefined,'截屏要求审批'),'permission')
  assert.equal(captureNeedsRetry(409,'screen_locked','locked'),'permission')
  assert.equal(captureNeedsRetry(403,undefined,'denied'),'permission')
  const resume=frameResume(), active=new AbortController()
  let calls=0
  active.abort()
  resume.request(active,()=>calls++)
  resume.pause()
  resume.settled()
  resume.cancel()
  resume.request(null,()=>calls++)
  assert.equal(resume.paused,true)
  assert.equal(calls,0)
  resume.allow()
  resume.request(null,()=>calls++)
  assert.equal(calls,1)
})

test('rapid foreground return waits for aborted frame and resumes exactly once',()=>{
  const resume=frameResume(), slot={current:null}, events=[]
  const old=beginFrame(false,slot)
  resume.request(old,()=>events.push('overlap'))
  old.abort()
  resume.request(old,()=>events.push('stale'))
  resume.request(old,()=>events.push(beginFrame(false,slot)))
  assert.deepEqual(events,[])
  slot.current=null
  resume.settled()
  resume.settled()
  assert.ok(slot.current instanceof AbortController)
  assert.deepEqual(events,[slot.current])
  slot.current.abort()
  resume.request(slot.current,()=>events.push('closed'))
  resume.cancel()
  resume.settled()
  assert.equal(events.length,1)
  resume.request(null,()=>events.push('visible'))
  assert.equal(events[1],'visible')
})

test('wheel and click stay on the scaled monitor including negative origins',()=>{
  const view={width:1920,height:1080,origin_x:-1920,origin_y:-80}
  const rect={left:10,top:20,width:480,height:270}
  assert.deepEqual(screenPoint(view,rect,490,290),{x:-1,y:999})
  assert.deepEqual(screenPoint(view,rect,0,0),{x:-1920,y:-80})
  assert.deepEqual(screenPoint(view,rect,250,155),{x:-960,y:460})
  assert.equal(screenPoint(view,{...rect,width:0},10,20),null)
})

test('adaptive, fixed and HD profiles',()=>{
  assert.equal(profile('auto',380,20).max_width,640)
  assert.deepEqual(profile('auto',2200,1800),{max_width:960,quality:55})
  assert.equal(profile('1920',380,2000).max_width,1920)
  assert.deepEqual(profile('hd',380,2000),{max_width:3840,quality:92})
})
test('active holder only, no expired grant',()=>{
  const until=Date.now()+60000
  assert.ok(canControl(true,'a','a',until))
  assert.ok(!canControl(false,'a','a',until))
  assert.ok(!canControl(true,'a','b',until))
  assert.ok(!canControl(true,'a','a',0))
})
test('keyboard capture keeps Shift for navigation, Unicode for text and Escape local',()=>{
  assert.deepEqual(keyboardInput({key:'Tab',shiftKey:true}),{action:'hotkey',keys:['shift','tab']})
  assert.deepEqual(keyboardInput({key:'ArrowLeft',ctrlKey:true,shiftKey:true}),{action:'hotkey',keys:['ctrl','shift','left']})
  assert.deepEqual(keyboardInput({key:'F12'}),{action:'key',key:'f12'})
  assert.deepEqual(keyboardInput({key:'B',shiftKey:true}),{action:'type',text:'B'})
  assert.deepEqual(keyboardInput({key:'中'}),{action:'type',text:'中'})
  assert.equal(keyboardInput({key:'Escape'}),undefined)
  assert.equal(keyboardInput({key:'Shift',shiftKey:true}),undefined)
  assert.equal(keyboardInput({key:'Enter',isComposing:true}),undefined)
})
test('slow input keeps the last position, ordered clicks and typed characters',async()=>{
  const first=Promise.withResolvers(), events=[]
  const queue=inputQueue(async args=>{ events.push(args); if(events.length===1)await first.promise },assert.fail,0)
  queue.push({action:'move',x:1})
  queue.push({action:'move',x:2})
  queue.push({action:'move',x:3})
  queue.push({action:'click',x:3})
  queue.push({action:'click',x:3})
  queue.push({action:'type',text:'a'},true)
  queue.push({action:'type',text:'好'},true)
  queue.push({action:'key',key:'enter'},true)
  queue.push({action:'move',x:4})
  queue.push({action:'move',x:5})
  assert.equal(events.length,1)
  first.resolve()
  await new Promise(setImmediate)
  assert.deepEqual(events,[{action:'move',x:1},{action:'move',x:3},{action:'click',x:3},{action:'click',x:3},
    {action:'type',text:'a好'},{action:'key',key:'enter'},{action:'move',x:5}])
})
test('cancel aborts the in-flight request and discards queued input; failures do not replay', async()=>{
  const first=Promise.withResolvers(), events=[], errors=[]
  const queue=inputQueue(async (args,silent,signal)=>{
    events.push(signal)
    if(events.length===1)await first.promise
    else throw Error('denied')
  },msg=>errors.push(msg),0)
  queue.push({action:'move',x:1})
  queue.push({action:'type',text:'discarded'})
  queue.clear()
  assert.ok(events[0].aborted)
  first.resolve()
  await new Promise(setImmediate)
  assert.equal(events.length,1)
  queue.push({action:'key',key:'enter'})
  queue.push({action:'click'})
  await new Promise(setImmediate)
  assert.deepEqual(errors,['denied'])
  assert.equal(events.length,2)
})
test('movement rate limit schedules a trailing update and wheel ticks combine',async t=>{
  t.mock.timers.enable({apis:['setTimeout']})
  let now=0
  t.mock.method(performance,'now',()=>now)
  const events=[]
  const queue=inputQueue(async a=>{events.push(a)},assert.fail)
  queue.push({action:'move',x:1})
  await new Promise(setImmediate)
  queue.push({action:'move',x:2})
  queue.push({action:'move',x:3})
  assert.equal(events.length,1)
  now=25
  t.mock.timers.tick(25)
  queue.push({action:'wheel',delta:1})
  queue.push({action:'wheel',delta:2})
  queue.push({action:'wheel',wheel_at_point:true,x:-5,y:0,delta:1})
  queue.push({action:'wheel',wheel_at_point:true,x:-5,y:0,delta:1})
  queue.push({action:'wheel',wheel_at_point:true,x:0,y:0,delta:1})
  await new Promise(setImmediate)
  assert.deepEqual(events,[{action:'move',x:1},{action:'move',x:3},{action:'wheel',delta:3},
    {action:'wheel',wheel_at_point:true,x:-5,y:0,delta:2},{action:'wheel',wheel_at_point:true,x:0,y:0,delta:1}])
})
test('drop validates names and cancels before append',async()=>{
  const controller=new AbortController(), writes=[]
  const write=async(data,append)=>{writes.push([data.byteLength,append]);controller.abort()}
  await assert.rejects(transfer(new File(['x'],'../x'),controller.signal,write))
  await assert.rejects(transfer(new File([new Uint8Array(900000)],'a'),controller.signal,write),{name:'AbortError'})
  assert.deepEqual(writes,[[786432,false]])
  await transfer(new File([new Uint8Array(800000)],'a'),new AbortController().signal,write)
  assert.deepEqual(writes.at(-1),[13568,true])
})
test('canvas draws patch, refuses wrong frame, aborts and reconnects',async t=>{
  const draws=[], signal=new AbortController()
  const canvas={width:100,height:100,getContext:()=>({drawImage:(_,x,y)=>draws.push([x,y])})}
  t.mock.method(globalThis,'fetch',async(_,opts)=>new Response('img',{headers:{'X-Frame-ID':'next',...(opts.headers['X-Frame-Base']?{'X-Frame-Offset':'10,20'}:{})}}))
  globalThis.createImageBitmap=async()=>({width:20,height:10,close(){}})
  t.after(()=>delete globalThis.createImageBitmap)
  assert.equal((await drawFrame(canvas,'test','base',signal.signal)).kind,'局部')
  await assert.rejects(drawFrame(canvas,'test','base',signal.signal,'stale'))
  assert.equal((await drawFrame(canvas,'test','',signal.signal)).kind,'整帧')
  await assert.rejects(drawFrame(canvas,'test','base',signal.signal),/越界/)
  signal.abort()
  await assert.rejects(drawFrame(canvas,'test','',signal.signal),{name:'AbortError'})
  assert.deepEqual(draws,[[10,20],[0,0]])
})

test('reject malformed patches before decoding and cancel cached reuse',async t=>{
  const controller=new AbortController()
  let response
  t.mock.method(globalThis,'fetch',async()=>response)
  for(const offset of ['',',2','1,','1,2,3','0x10,1','1,2']){
    const headers={'X-Frame-Offset':offset}
    if(offset!=='1,2')headers['X-Frame-ID']='next'
    response=new Response('img',{headers})
    await assert.rejects(drawFrame({},'test','base',controller.signal),/局部帧信息无效/)
    assert.equal(response.bodyUsed,false)
  }
  response=new Response(null,{status:204,headers:{'X-Frame-ID':'base'}})
  assert.equal((await drawFrame({},'test','base',controller.signal)).bytes,0)
  controller.abort()
  await assert.rejects(drawFrame({},'test','base',controller.signal),{name:'AbortError'})
})

test('hidden tabs pause and outstanding frames cannot overlap',async()=>{
  const slot={current:null}
  assert.equal(beginFrame(true,slot),null)
  const controller=beginFrame(false,slot)
  assert.equal(beginFrame(false,slot),null)
  controller.abort()
  assert.ok(controller.signal.aborted)
  slot.current=null
  assert.ok(beginFrame(false,slot))
})
