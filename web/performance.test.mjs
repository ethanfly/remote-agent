import test from 'node:test'
import assert from 'node:assert/strict'
import { setTimeout as wait } from 'node:timers/promises'
import { batchChunks } from './src/stream.ts'

test('持续单消息输入时刷新 10–20 Hz，终稿无丢失或重复', async t => {
  let input = ''
  let output = ''
  const ticks = []
  const batch = batchChunks((id, text) => {
    assert.equal(id, 'reply')
    ticks.push(performance.now())
    output += text
  })
  const start = performance.now()
  while (performance.now() - start < 3000) {
    const part = String.fromCharCode(65 + input.length % 26)
    input += part
    batch.push('reply', part)
    await wait(5)
  }
  const seconds = (performance.now() - start) / 1000
  const rate = ticks.length / seconds
  t.diagnostic(`${seconds.toFixed(3)}s input=${input.length} (${(input.length / seconds).toFixed(2)}Hz) updates=${ticks.length} (${rate.toFixed(2)}Hz) first=${(ticks[0] - start).toFixed(2)}ms`)
  batch.flush()
  assert.equal(output, input)
  assert.ok(rate >= 10 && rate <= 20)
})
