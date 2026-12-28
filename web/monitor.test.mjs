import test from 'node:test'
import assert from 'node:assert/strict'
import {sample,estimate} from './src/monitor.ts'
test('监控区分零、未知、部分计费和首字样本',()=>{
 assert.equal(sample({Sum:0,Known:0},1),'未知')
 assert.equal(sample({Sum:0,Known:1},1),'0')
 assert.equal(sample({Sum:40,Known:2},3,true),'20 ms（1 次未知）')
 assert.equal(estimate({Priced:0,Count:1,Cost:0}),'未知')
 assert.equal(estimate({Priced:1,Count:2,Cost:0.000038}),'¥0.000038（另有 1 次未知）')
})
