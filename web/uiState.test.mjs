import test from 'node:test'
import assert from 'node:assert/strict'
import { chooseRestoredId, chooseRestoredModel, readUiPrefs, writeUiPrefs } from './src/uiState.ts'

function memoryStorage() {
  const data = new Map()
  return {
    getItem: (key) => (data.has(key) ? data.get(key) : null),
    setItem: (key, value) => data.set(key, String(value)),
    removeItem: (key) => data.delete(key),
  }
}

test('按用户隔离保存并恢复设备、会话与模型', () => {
  const store = memoryStorage()
  writeUiPrefs('u1', { deviceId: 'dev-2', sessionId: 'ses-9', modelId: 'mdl-b' }, store)
  assert.deepEqual(readUiPrefs('u1', store), { deviceId: 'dev-2', sessionId: 'ses-9', modelId: 'mdl-b' })
  assert.deepEqual(readUiPrefs('u2', store), {})
  writeUiPrefs('u1', { sessionId: '' }, store)
  assert.deepEqual(readUiPrefs('u1', store), { deviceId: 'dev-2', modelId: 'mdl-b' })
})

test('旧状态不存在或损坏时安全回退', () => {
  const store = memoryStorage()
  store.setItem('ra_ui_state_v1:u1', '{not-json')
  assert.deepEqual(readUiPrefs('u1', store), {})
  store.setItem('ra_ui_state_v1:u1', JSON.stringify({ deviceId: 3, sessionId: 'ok' }))
  assert.deepEqual(readUiPrefs('u1', store), { sessionId: 'ok' })
})

test('刷新优先恢复保存的设备/会话/模型，失效 ID 回退默认值', () => {
  assert.equal(chooseRestoredId('', 'dev-saved', ['dev-a', 'dev-saved']), 'dev-saved')
  assert.equal(chooseRestoredId('dev-current', 'dev-saved', ['dev-a', 'dev-saved', 'dev-current']), 'dev-current')
  assert.equal(chooseRestoredId('', 'dev-missing', ['dev-a', 'dev-b']), 'dev-a')
  assert.equal(chooseRestoredId('', undefined, []), '')
  const models = [
    { id: 'm-default', is_default: true },
    { id: 'm-saved', is_default: false },
  ]
  assert.equal(chooseRestoredModel('', 'm-saved', models), 'm-saved')
  assert.equal(chooseRestoredModel('', 'gone', models), 'm-default')
  assert.equal(chooseRestoredModel('', 'gone', [{ id: 'm-1' }]), 'm-1')
  assert.equal(chooseRestoredModel('', undefined, []), '')
})
