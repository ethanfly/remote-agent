import test from 'node:test'
import assert from 'node:assert/strict'
import { deviceBlock, mergeCatalog, modelRow } from './src/endpointModels.ts'

test('拉取模型时仅保留原有选择，新模型去重并保持未勾选', () => {
  const saved = modelRow('existing', { id: 'model-1', name: '原有别名', reasoning_effort: 'high' })
  const manual = { ...modelRow('manual'), manual: true, checked: true }
  const catalog = [{ id: 'existing', auto_effort: 'medium' }, { id: 'recent' }, { id: ' recent ' }, { id: '' }]
  const rows = mergeCatalog([saved, manual], catalog)
  assert.deepEqual(
    rows.map((r) => [r.model, r.checked]),
    [
      ['existing', true],
      ['manual', true],
      ['recent', false],
    ],
  )
  assert.equal(rows[0].reasoning_effort, 'high')
  assert.equal(rows[0].auto_effort, 'medium')
  assert.equal(rows[0].name, '原有别名')
  rows[0].checked = false
  rows[2].checked = true
  const refreshed = mergeCatalog(rows, [...catalog, { id: 'new' }])
  assert.deepEqual(
    refreshed.map((r) => r.checked),
    [false, true, true, false],
  )
  assert.deepEqual(
    mergeCatalog(refreshed, []).map((r) => r.model),
    ['existing', 'manual', 'recent'],
  )
})

test('微信允许本人全控和离线设备，阻止共享、急停、吊销的设备', () => {
  const own = { owner_id: 'u1', status: 'online', paused: false, policy: { full_control: true } }
  assert.equal(deviceBlock(own, 'u1'), '')
  assert.equal(deviceBlock({ ...own, status: 'offline' }, 'u1'), '')
  assert.match(deviceBlock(own, 'u2'), /所有者/)
  assert.match(deviceBlock({ ...own, paused: true }, 'u1'), /急停/)
  assert.match(deviceBlock({ ...own, status: 'revoked' }, 'u1'), /吊销/)
})
