import test from 'node:test'
import assert from 'node:assert/strict'
import {profile,canControl,moveGate,drawFrame,transfer} from './src/screenStream.ts'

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
test('movement single flight, rate limit and recovery',async()=>{
  const gate=moveGate(), events=[]
  const send=async()=>{events.push(1)}
  const first=gate(0,send)
  await gate(200,send)
  await first
  await gate(90,send)
  await gate(300,send)
  assert.equal(events.length,2)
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
  const {beginFrame}=await import('./src/screenStream.ts')
  const slot={current:null}
  assert.equal(beginFrame(true,slot),null)
  const controller=beginFrame(false,slot)
  assert.equal(beginFrame(false,slot),null)
  controller.abort()
  assert.ok(controller.signal.aborted)
  slot.current=null
  assert.ok(beginFrame(false,slot))
})
