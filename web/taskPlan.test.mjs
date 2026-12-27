import test from 'node:test'
import assert from 'node:assert/strict'
import { stepView } from './src/taskPlan.ts'

const step = { Started: 100, Elapsed: 50, Skipped: false }
test('running checkpoint locks current step and accumulates retry time', () => {
  assert.deepEqual(stepView('running', 1, 1, step, 300), { editable: false, status: '执行中', elapsed: 250 })
  assert.equal(stepView('pausing', 1, 2, step, 300).editable, true)
  assert.equal(stepView('paused', 1, 0, step, 300).editable, false)
})
test('reconnected interrupted and skipped steps have frozen time', () => {
  assert.deepEqual(stepView('confirm', 1, 1, step, 900), { editable: false, status: '待核查', elapsed: 50 })
  assert.equal(stepView('completed', 2, 1, { ...step, Skipped: true }, 900).status, '已跳过')
})
