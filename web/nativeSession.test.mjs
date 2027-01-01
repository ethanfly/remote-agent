import { test } from 'node:test'
import assert from 'node:assert/strict'
import { canResumeNative, collectWorkDirs, matchesNativeEvent, nativeActive, nativeControl, nativeSlot, providerModelPresets, resumeID } from './src/nativeSession.ts'
import { subscribeNative } from './src/nativeEvents.ts'

test('原生事件同时校验设备、Agent、目录、历史会话和轮次，拒绝旧事件', () => {
  const scope = { device: 'pc', provider: 'codex', root: '/work', id: 'a'.repeat(64) }
  const event = { device: 'pc', provider: 'codex', root: '/work', session_id: scope.id, key: 'turn', state: { Key: 'turn' } }
  const matches = payload => matchesNativeEvent(scope, 'turn', payload)
  assert.ok(matches(event))
  for (const field of ['device', 'provider', 'root', 'session_id', 'key']) {
    assert.equal(matches({ ...event, [field]: 'other' }), false)
  }
  assert.equal(matches({ ...event, state: undefined }), false)
  assert.equal(matches({ ...event, state: { Key: 'old' } }), false)
  assert.equal(matchesNativeEvent(scope, '', { ...event, key: '' }), false)
  assert.equal(matches({ ...event, session_id: '' }), false)
  assert.ok(matchesNativeEvent({ ...scope, id: '' }, 'turn', { ...event, session_id: '' }))
})

test('并行轮次共用一个 SSE，取消订阅只影响相应标签，最后退出时释放连接', async t => {
  const sources = [], opened = Promise.withResolvers()
  class Source extends EventTarget {
    constructor() { super(); sources.push(this); opened.resolve(this) }
    closed = false
    close() { this.closed = true }
    emit(data) { this.dispatchEvent(new MessageEvent('native_chat', { data })) }
  }
  const original = Object.getOwnPropertyDescriptors(globalThis)
  const globals = { document: new EventTarget(), window: Object.assign(new EventTarget(), { setTimeout }), navigator: { onLine: true }, EventSource: Source }
  for (const [name, value] of Object.entries(globals)) Object.defineProperty(globalThis, name, { configurable: true, value })
  const received = []
  const one = subscribeNative(e => received.push('one-' + e.key))
  const two = subscribeNative(e => received.push('two-' + e.key))
  t.after(() => {
    one.close(); two.close()
    for (const name of Object.keys(globals)) {
      if (original[name]) Object.defineProperty(globalThis, name, original[name])
      else delete globalThis[name]
    }
  })
  const channel = await opened.promise
  channel.onopen()
  assert.ok(one.connected && two.connected)
  channel.emit('invalid')
  channel.emit(JSON.stringify({ key: 'a', state: {} }))
  one.close()
  assert.equal(channel.closed, false)
  channel.emit(JSON.stringify({ key: 'b', state: {} }))
  two.close()
  assert.equal(sources.length, 1)
  assert.equal(channel.closed, true)
  assert.deepEqual(received, ['one-a', 'two-a', 'two-b'])
})

test('返回已完成的对话时，可恢复另一浏览器在同一会话发起的新轮次', () => {
  const id = 'a'.repeat(64)
  const state = { Active: true, Done: false, Key: 'new', Previous: id }
  assert.equal(canResumeNative(state, id, 'old'), true)
  assert.equal(canResumeNative(state, id, 'new'), false)
  assert.equal(canResumeNative(state, '', 'old'), false)
  assert.equal(canResumeNative({ ...state, Previous: '' }, '', ''), true)
  for (const patch of [{ Done: true }, { Active: false }, { Key: '' }, { Previous: 'b'.repeat(64) }]) {
    assert.equal(canResumeNative({ ...state, ...patch }, id, 'old'), false)
  }
})

test('原生轮次按设备、工作区、Agent、历史 ID 隔离，停止和刷新保留原会话', () => {
  const scope = { device: 'pc', provider: 'pi', root: '/work', id: '' }
  for (const action of ['stop', 'status']) {
    assert.deepEqual(nativeControl(action, 'turn', scope.root, scope.provider, 'abc'), {
      Action: action, Key: 'turn', Root: '/work', Provider: 'pi', ID: 'abc',
    })
  }
  assert.deepEqual(nativeActive('/work', 'codex', 'abc'), {
    Action: 'active', Root: '/work', Provider: 'codex', ID: 'abc',
  })
  const slots = ['opencode', 'antigravity', 'valimart'].map(provider => nativeSlot({ ...scope, provider, id: 'abc' }))
  assert.equal(new Set(slots).size, 3)
  for (const field of Object.keys(scope)) {
    assert.notEqual(nativeSlot(scope), nativeSlot({ ...scope, [field]: 'other' }))
  }
  assert.equal(resumeID('', { ID: 'native-id' }), 'native-id')
  assert.equal(resumeID('', { Previous: 'native-id', ID: '', Done: true }), 'native-id')
  assert.equal(resumeID('selected', { ID: '', Done: false }), 'selected')
})

test('工作目录候选去重、过滤通配符并按默认/历史/授权排序，模型预设覆盖全部主流 provider', () => {
  const dirs = collectWorkDirs(['*', 'D:\\work\\a', 'D:\\work\\b'], 'D:\\work\\default', ['D:\\work\\b', 'D:\\work\\recent', ''])
  assert.deepEqual(dirs, ['D:\\work\\default', 'D:\\work\\b', 'D:\\work\\recent', 'D:\\work\\a'])
  for (const p of ['codex', 'claude', 'opencode', 'antigravity', 'valimart', 'pi']) {
    assert.ok(providerModelPresets(p).length > 0, `expected model presets for ${p}`)
  }
  assert.deepEqual(providerModelPresets('unknown'), [])
})
