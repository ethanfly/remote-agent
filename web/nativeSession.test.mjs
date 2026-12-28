import { test } from 'node:test'
import assert from 'node:assert/strict'
import { nativeSlot, resumeID } from './src/nativeSession.ts'

test('原生轮次按设备、工作区、Agent、历史 ID 隔离，停止和刷新保留原会话', () => {
  const scope = { device: 'pc', provider: 'pi', root: '/work', id: '' }
  const slots = ['opencode', 'antigravity', 'valimart'].map(provider => nativeSlot({ ...scope, provider, id: 'abc' }))
  assert.equal(new Set(slots).size, 3)
  for (const field of Object.keys(scope)) {
    assert.notEqual(nativeSlot(scope), nativeSlot({ ...scope, [field]: 'other' }))
  }
  assert.equal(resumeID('', { ID: 'native-id' }), 'native-id')
  assert.equal(resumeID('', { Previous: 'native-id', ID: '', Done: true }), 'native-id')
  assert.equal(resumeID('selected', { ID: '', Done: false }), 'selected')
})
