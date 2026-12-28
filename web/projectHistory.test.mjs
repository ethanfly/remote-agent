import test from 'node:test'
import assert from 'node:assert/strict'
import {groups,applyRows} from './src/projectHistory.ts'
test('任务倒序处理同文件多次修改，跳过已处理，冲突即停止',async()=>{
 const rows=[1,2,3,4,5].map(ID=>({ID,Task:ID===2?'':'t',State:ID===4?'keep':'pending',Path:'a'}))
 const g=groups(rows);assert.equal(g.length,2);const ids=[]
 await assert.rejects(applyRows(g[0],async r=>{ids.push(r.ID);if(r.ID===3)throw Error('conflict')}),/conflict/)
 assert.deepEqual(ids,[5,3]);assert.equal(g[1][0].ID,2)
})
