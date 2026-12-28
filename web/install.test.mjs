import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readInstall } from './src/installStream.ts'

test('安装进度跨分片，丢弃额外日志，断线不报告成功', async () => {
  const stream = text => new ReadableStream({start(controller) {
    for (const byte of new TextEncoder().encode(text)) controller.enqueue(Uint8Array.of(byte))
    controller.close()
  }})
  const log = []
  const progress = '{"Status":"verify","output":"私有输出"}\n'
  const result = await readInstall(stream(progress + '{"Status":"installed"}\n'), line => log.push(line))
  assert.deepEqual(log, ['正在核验安装包'])
  assert.equal(result.Status, 'installed')
  await assert.rejects(readInstall(stream(progress), () => {}), /中断/)
})
