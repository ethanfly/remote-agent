import test from 'node:test'
import assert from 'node:assert/strict'
import { inventoryState } from './src/inventoryState.ts'

test('Agent 中心按设备隔离，离线、暂停、撤权、旧端清空状态', () => {
  const device = { id: 'a', owner_id: 'u', policy: { agent_center_owner: 'u' }, status: 'online', capabilities: ['agents.probe'] }
  const state = inventoryState(device)
  assert.equal(state.reason, '')
  assert.notEqual(state.key, inventoryState({ ...device, id: 'b' }).key)
  for (const change of [{ status: 'offline' }, { paused: true }, { policy: {} }, { capabilities: [] }, { owner_id: 'v' }]) {
    const blocked = inventoryState({ ...device, ...change })
    assert.ok(blocked.reason)
    assert.notEqual(state.key, blocked.key)
  }
  assert.notEqual(state.key, inventoryState({ ...device, allowed_roots: ['/project'] }).key)
  assert.notEqual(state.key, inventoryState({ ...device, capabilities: ['agents.probe', 'agents.history'] }).key)
  assert.deepEqual(inventoryState({ ...device }), state)
})
