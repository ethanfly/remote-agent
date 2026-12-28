import test from 'node:test'
import assert from 'node:assert/strict'
import { applySessionRunning, mergeSessionList, readSessionRunning, recordSessionRunning } from './src/sessionStatus.ts'

const list = [
  { id: 'chat-a', title: 'A', running: false },
  { id: 'chat-b', title: 'B', running: true },
]

test('校验会话进行中事件，忽略缺字段或非布尔负载', () => {
  assert.deepEqual(readSessionRunning({ session_id: 'chat-a', running: true }), { session_id: 'chat-a', running: true })
  assert.deepEqual(readSessionRunning({ session_id: 'chat-a', running: false }), { session_id: 'chat-a', running: false })
  for (const bad of [null, undefined, 'x', {}, { session_id: 'chat-a' }, { session_id: '', running: true }, { session_id: 'chat-a', running: 'true' }]) {
    assert.equal(readSessionRunning(bad), null)
  }
})

test('事件只更新目标会话，切换会话时其他会话状态保持', () => {
  const started = applySessionRunning(list, 'chat-a', true)
  assert.equal(started[0].running, true)
  assert.equal(started[1].running, true)
  assert.equal(list[0].running, false)
  const paused = applySessionRunning(started, 'chat-b', false)
  assert.deepEqual(paused.map(s => [s.id, s.running]), [['chat-a', true], ['chat-b', false]])
  assert.equal(applySessionRunning(list, 'missing', true), list)
  assert.equal(applySessionRunning(list, 'chat-a', false), list)
})

test('刷新列表时只覆盖请求期间到达的事件，旧列表不会抹掉新状态', () => {
  const overrides = new Map()
  recordSessionRunning(overrides, 'chat-a', true, 1)
  recordSessionRunning(overrides, 'chat-b', false, 2)
  // Request started at seq 1: chat-a event predates the request, so the authoritative list wins.
  const merged = mergeSessionList(list, overrides, 1)
  assert.deepEqual(merged.map(s => [s.id, s.running]), [['chat-a', false], ['chat-b', false]])
})

test('刷新期间到达的结束或取消事件优先于过期响应，重连回放后状态可靠', () => {
  const overrides = new Map()
  // Stale response still says chat-b is running; a false event arrives during the request.
  recordSessionRunning(overrides, 'chat-b', false, 3)
  const merged = mergeSessionList(list, overrides, 2)
  assert.equal(merged.find(s => s.id === 'chat-b').running, false)
  // Reconnect replay: true then false ends idle; true then false again keeps the latest override.
  recordSessionRunning(overrides, 'chat-a', true, 4)
  recordSessionRunning(overrides, 'chat-a', false, 5)
  assert.equal(overrides.get('chat-a').running, false)
  assert.equal(mergeSessionList(list, overrides, 0).find(s => s.id === 'chat-a').running, false)
  // Normalize missing running from older payloads.
  assert.deepEqual(mergeSessionList([{ id: 'legacy' }], overrides, 0)[0].running, false)
})

test('事件覆盖表按会话保留最新值并限制容量', () => {
  const overrides = new Map()
  recordSessionRunning(overrides, 'a', true, 1, 2)
  recordSessionRunning(overrides, 'b', true, 2, 2)
  recordSessionRunning(overrides, 'a', false, 3, 2)
  assert.deepEqual([...overrides.keys()], ['b', 'a'])
  assert.equal(overrides.get('a').running, false)
  recordSessionRunning(overrides, 'c', true, 4, 2)
  assert.deepEqual([...overrides.keys()], ['a', 'c'])
})
