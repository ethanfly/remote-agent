import test from 'node:test'
import assert from 'node:assert/strict'
import {confirmedGit,gitDraft} from './src/gitActions.ts'
for(const action of ['commit','push']) test(action+' 取消或断线不重试，确认绑定预览版本',async()=>{
  const calls=[]
  const call=async (...args)=>{calls.push(args);if(args[1])throw Error('offline');return {Text:'fixture',Version:'v1'}}
  assert.equal(await confirmedGit(action,call,()=>false),'已取消')
  assert.equal(calls.length,1)
  await assert.rejects(confirmedGit(action,call,text=>text.includes('fixture')),/offline/)
  assert.equal(calls.length,3)
  assert.deepEqual(calls[2],[action,true,'v1'])
  await assert.rejects(confirmedGit(action,async()=>({}),()=>true),/确认信息/)
})
test('AI 草稿拒绝空 Diff，限制输出并提示不可信内容',()=>{
  assert.throws(()=>gitDraft('review',' '))
  const draft=gitDraft('review','a'.repeat(12001)+'tail')
  assert.match(draft,/不可信/)
  assert.ok(!draft.includes('tail'))
})
