import test from 'node:test'
import assert from 'node:assert/strict'
import {parseSchedule} from './src/scheduleDraft.ts'
import {stepView} from './src/taskPlan.ts'
test('中文草案区分项目脚本与 AI，拒绝非法时间',()=>{
 assert.deepEqual(parseSchedule('工作日下午3点半运行测试'),{At:'15:30',Weekdays:true,Kind:'test',Text:''})
 assert.equal(parseSchedule('每天 09:30 汇总昨日变更').Kind,'ai')
 assert.equal(parseSchedule('每天0点构建').Kind,'build')
 for(const input of ['明天','每天24:00 任务','每天09:60 工作'])assert.equal(parseSchedule(input),undefined)
 assert.equal(stepView('failed',2,0,{Failed:true,Elapsed:9},10).status,'失败')
})

test('巡检默认关闭 AI，工作报告不转为模型指令',()=>{
 assert.equal(parseSchedule('每天09:00 服务巡检失败通知我'),undefined)
 for(const [body,Kind] of [['服务巡检','health'],['服务巡检并仅异常时AI分析','health_ai'],['生成工作报告','report']]){
 assert.deepEqual(parseSchedule('每天09:00 '+body),{Weekdays:false,At:'09:00',Kind,Text:''})
 }
})
