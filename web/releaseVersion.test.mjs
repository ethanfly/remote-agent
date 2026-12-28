import test from 'node:test'
import assert from 'node:assert/strict'
import { compareClientVersions, nextClientVersion } from './src/releaseVersion.ts'

test('自动构建版本号：服务端已升级时沿用服务端版本', () => {
  assert.equal(nextClientVersion('1.9.0', '1.4.0'), '1.9.0')
  assert.equal(nextClientVersion('1.9.0', ''), '1.9.0')
})

test('自动构建版本号：客户端已发布到同版或更高时递增补丁号', () => {
  assert.equal(nextClientVersion('1.9.0', '1.9.0'), '1.9.1')
  assert.equal(nextClientVersion('1.9.0', '1.10.2'), '1.10.3')
  assert.equal(nextClientVersion('1.9.0', '2.0'), '2.0.1')
})

test('版本比较按语义数字排序', () => {
  assert.ok(compareClientVersions('1.10.0', '1.9.9') > 0)
  assert.ok(compareClientVersions('1.9.0', '1.9.0') === 0)
  assert.ok(compareClientVersions('1.9.0-rc1', '1.9.0') === 0)
})
