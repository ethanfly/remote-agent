import test from 'node:test'
import assert from 'node:assert/strict'
import {
  attachmentCountOf,
  isSlashCommandPrompt,
  normalizeLiveInputMode,
  parseAgentDoneContinued,
  parsePendingInputs,
  parsePendingInputsEvent,
  pendingInputModeLabel,
  pendingInputStatusLabel,
} from './src/liveInput.ts'
import { readUiPrefs, writeUiPrefs } from './src/uiState.ts'

test('运行中发送方式归一化为 steer 或 queue', () => {
  assert.equal(normalizeLiveInputMode('queue'), 'queue')
  assert.equal(normalizeLiveInputMode('steer'), 'steer')
  assert.equal(normalizeLiveInputMode(''), 'steer')
  assert.equal(normalizeLiveInputMode(undefined), 'steer')
  assert.equal(normalizeLiveInputMode('bad'), 'steer')
})

test('斜杠指令识别与后端 /compact /context /clear 保持一致', () => {
  for (const ok of ['/compact', '/context', '/clear', '  /context  ', '/clear 全部']) {
    assert.equal(isSlashCommandPrompt(ok), true, ok)
  }
  for (const no of ['/compactabc', '/help', '普通消息', '说明 /clear 用法', '']) {
    assert.equal(isSlashCommandPrompt(no), false, no)
  }
})

test('待发列表解析过滤脏数据、去重并保持服务端顺序', () => {
  const items = parsePendingInputs([
    { id: 'in-2', session_id: 's', mode: 'queue', status: 'queued', content: '第二条', enqueued_at: 20, user_id: 'u' },
    null,
    { id: '', content: '无id' },
    { id: 'in-1', mode: 'unknown-mode', content: '第一条', status: 'pending' },
    { id: 'in-2', mode: 'queue', content: '重复的第二条' },
  ])
  assert.equal(items.length, 2)
  assert.deepEqual(items.map(i => i.id), ['in-2', 'in-1'])
  assert.equal(items[1].mode, 'steer')
  assert.equal(items[1].status, 'pending')
  assert.deepEqual(parsePendingInputs(null), [])
  assert.deepEqual(parsePendingInputs('x'), [])
})

test('pending_inputs SSE 事件解析支持 {items} 包装与数组，非法 JSON 返回 null 不误清空', () => {
  const fromWrap = parsePendingInputsEvent(JSON.stringify({ items: [{ id: 'a', mode: 'steer', content: 'hi' }] }))
  assert.equal(fromWrap?.length, 1)
  assert.equal(fromWrap[0].status, 'pending')
  const fromArr = parsePendingInputsEvent(JSON.stringify([]))
  assert.deepEqual(fromArr, [])
  assert.equal(parsePendingInputsEvent('{broken'), null)
  assert.equal(parsePendingInputsEvent('{}'), null)
  assert.equal(parsePendingInputsEvent('null'), null)
})

test('agent_done continued 标记仅在严格为 true 时保持忙碌', () => {
  assert.equal(parseAgentDoneContinued('{"continued":true}'), true)
  assert.equal(parseAgentDoneContinued('{"continued":false}'), false)
  assert.equal(parseAgentDoneContinued('{}'), false)
  assert.equal(parseAgentDoneContinued('not json'), false)
  assert.equal(parseAgentDoneContinued(''), false)
})

test('待发消息文案与附件数量', () => {
  assert.equal(pendingInputModeLabel('steer'), '引导')
  assert.equal(pendingInputModeLabel('queue'), '排队')
  assert.equal(pendingInputStatusLabel({ mode: 'queue', status: 'injecting' }), '排队中')
  assert.equal(pendingInputStatusLabel({ mode: 'steer', status: 'pending' }), '待注入')
  assert.equal(pendingInputStatusLabel({ mode: 'steer', status: 'injecting' }), '注入中')
  assert.equal(pendingInputStatusLabel({ mode: 'steer', status: 'steering' }), '待模型读取')
  assert.equal(attachmentCountOf({ attachment_ids: ['a', 'b'], attachments: [{ id: 'a' }] }), 2)
  assert.equal(attachmentCountOf({ attachments: [{ id: 'a' }] }), 1)
  assert.equal(attachmentCountOf({}), 0)
})

test('uiState 按用户缓存 inputMode，拒绝非法值且不影响其他偏好', () => {
  const mem = new Map()
  const storage = {
    getItem: k => mem.get(k) ?? null,
    setItem: (k, v) => { mem.set(k, String(v)) },
    removeItem: k => { mem.delete(k) },
  }
  writeUiPrefs('u1', { modelId: 'm1' }, storage)
  writeUiPrefs('u1', { inputMode: 'queue' }, storage)
  assert.deepEqual(readUiPrefs('u1', storage), { modelId: 'm1', inputMode: 'queue' })
  assert.deepEqual(readUiPrefs('u2', storage), {})

  writeUiPrefs('u1', { inputMode: 'invalid' }, storage)
  assert.deepEqual(readUiPrefs('u1', storage), { modelId: 'm1' })

  writeUiPrefs('u1', { inputMode: 'steer' }, storage)
  mem.set('ra_ui_state_v1:u1', JSON.stringify({ modelId: 'm1', inputMode: 'bogus' }))
  assert.deepEqual(readUiPrefs('u1', storage), { modelId: 'm1' })
})
