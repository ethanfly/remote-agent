import test from 'node:test'
import assert from 'node:assert/strict'
import { shortcuts, terminalEndpoint, terminalSize, terminalCursor } from './src/terminalWire.ts'

test('同源终端连接及手机快捷键', () => {
  assert.equal(terminalEndpoint({ protocol: 'https:', host: 'fixture.invalid' }, 'a/b'), 'wss://fixture.invalid/api/v1/devices/a%2Fb/terminal')
  assert.equal(shortcuts['Ctrl+C'], '\x03')
  assert.equal(shortcuts['↑'], '\x1b[A')
  assert.equal(shortcuts['回车'], '\r')
  assert.deepEqual(terminalSize(336, 400, 8, 16), {Cols: 40, Rows: 25})
  assert.deepEqual(terminalSize(99999, 1, 8, 16), {Cols: 500, Rows: 2})
})

test('终端回放按序号去重，识别过期缺口', () => {
  assert.equal(terminalCursor(3, 2), 'duplicate')
  assert.equal(terminalCursor(3, 3), 'duplicate')
  assert.equal(terminalCursor(3, 4), 'append')
  assert.equal(terminalCursor(3, 7), 'gap')
  assert.throws(() => terminalCursor(3, -1))
})
