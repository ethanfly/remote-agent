import test from 'node:test'
import assert from 'node:assert/strict'
import {accessUnit, startScreenVideo, videoEndpoint, videoInfo} from './src/screenVideo.ts'

const geometry = {width:2560,height:1440,origin_x:-2560,origin_y:0,out_width:1920,out_height:1080,monitor:2,monitors:2}
const key = Uint8Array.of(0,0,0,1,9,16,0,0,1,0x67,0x42,0xc0,0x2a,0,0,0,1,0x68,2,0,0,1,0x65,0).buffer
const delta = Uint8Array.of(0,0,1,0x41,2,3).buffer

test('private video URL and geometry preserve native multi-monitor coordinates',()=>{
  assert.equal(videoEndpoint({protocol:'https:',host:'local'},'d/2',42,2,1920),
    'wss://local/api/v1/devices/d%2F2/screen-video?grant=42&monitor=2&width=1920')
  assert.deepEqual(videoInfo(JSON.stringify(geometry),2,1920),geometry)
  for (const bad of [{monitor:1},{width:0},{out_width:1921},{out_width:1919},{origin_x:'0'},{monitors:1},{out_height:0}]) {
    assert.throws(()=>videoInfo(JSON.stringify({...geometry,...bad}),2,1920))
  }
  assert.throws(()=>videoInfo(JSON.stringify(geometry),2,1280))
})
test('Annex B SPS determines codec, and only IDR is a key frame',()=>{
  assert.deepEqual(accessUnit(new Uint8Array(key)),{key:true,codec:'avc1.42c02a',pps:true})
  assert.deepEqual(accessUnit(new Uint8Array(delta)),{key:false,codec:'',pps:false})
  assert.throws(()=>accessUnit(Uint8Array.of(0,0,1,9)))
})

function fixture(t) {
  let ws, decoder, draw, allowed=true
  const frames=[], paints=[], ends=[], acks=[], ready=[]
  const window = Object.assign(new EventTarget(),{location:{protocol:'https:',host:'local'},isSecureContext:true,setInterval,clearInterval})
  const document = Object.assign(new EventTarget(),{hidden:false})
  const globals = {document,window,
    WebSocket: class {
      static OPEN=1
      readyState=1
      constructor(){ws=this}
      send(text){acks.push(text)}
      close(){this.readyState=3}
    },
    VideoDecoder:class {
      constructor({output}){decoder=this;this.output=output}
      configure({codec}){this.codec=codec}
      decode(){
        const f={displayWidth:1920,displayHeight:1080,n:frames.length,closed:false,close(){this.closed=true}}
        frames.push(f);this.output(f)
      }
      close(){this.state='closed'}
    },
    EncodedVideoChunk:class {},
    requestAnimationFrame:fn=>{draw=fn;return 1},cancelAnimationFrame:()=>{draw=null},
  }
  const originals=Object.getOwnPropertyDescriptors(globalThis)
  for(const [k,v] of Object.entries(globals))Object.defineProperty(globalThis,k,{value:v,configurable:true})
  const canvas={width:10,getContext:()=>({drawImage:f=>paints.push(f.n)})}
  const stop=startScreenVideo({device:'d',grant:1,monitor:2,width:1920,canvas,allowed:()=>allowed,
    ready:info=>ready.push(info),stats:()=>{},ended:msg=>ends.push(msg)})
  t.after(()=>{
    stop()
    for(const k of Object.keys(globals)) {
      if(originals[k])Object.defineProperty(globalThis,k,originals[k]);else delete globalThis[k]
    }
  })
  ws.onmessage({data:JSON.stringify(geometry)})
  return {ws,canvas,frames,paints,ends,acks,ready,document,decoder:()=>decoder,draw:()=>draw?.(),deny:()=>{allowed=false},send:data=>ws.onmessage({data})}
}
test('decode every reference, paint only latest and discard frames immediately on tab hide',t=>{
  const f=fixture(t)
  f.send(key); f.send(delta)
  assert.equal(f.decoder().codec,'avc1.42c02a')
  assert.deepEqual(f.acks,['+','+'])
  assert.ok(f.frames[0].closed)
  assert.equal(f.ready.length,0)
  f.draw()
  assert.deepEqual(f.paints,[1])
  assert.deepEqual(f.ready,[geometry])
  f.send(delta)
  f.document.hidden=true
  f.document.dispatchEvent(new Event('visibilitychange'))
  f.draw();f.send(delta)
  assert.equal(f.canvas.width,0)
  assert.ok(f.frames.every(f=>f.closed))
  assert.equal(f.decoder().state,'closed')
  assert.equal(f.ws.readyState,3)
  assert.deepEqual(f.paints,[1])
  assert.equal(f.ends.length,1)
})
test('grant lost between decoding and draw blanks the canvas',t=>{
  const f=fixture(t)
  f.send(key); f.deny(); f.draw()
  assert.equal(f.canvas.width,0)
  assert.equal(f.paints.length,0)
  assert.equal(f.ws.readyState,3)
})
test('a stream cannot start on a delta',t=>{
  const f=fixture(t)
  f.send(delta)
  assert.equal(f.ws.readyState,3)
  assert.equal(f.acks.length,0)
})
