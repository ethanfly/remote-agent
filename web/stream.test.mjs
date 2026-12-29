import test from 'node:test'
import assert from 'node:assert/strict'
import { mergeAssistant } from './src/stream.ts'

test('流式文本按消息合并，重连收到终稿不会重复', () => {
  const first = { id: 'a', content: '早' }
  const other = { id: 'b', content: '另一条' }
  let messages = mergeAssistant([other], first, true)
  messages = mergeAssistant(messages, { ...first, content: '安' }, true)
  assert.equal(messages[1].content, '早安')
  const final = { ...first, content: '早安，世界' }
  messages = mergeAssistant(messages, final, false)
  assert.deepEqual(mergeAssistant(messages, final, false), [other, final])
})

import { usageText } from './src/stream.ts'
test('用量未知、零命中和供应商缓存字段', () => {
  assert.match(usageText(null), /Token 未知.*缓存命中 未知/)
  assert.equal(usageText({prompt_tokens: 5, completion_tokens: 2, prompt_tokens_details: {cached_tokens: 0}}), 'Token 7 输入 5 输出 2 缓存命中 0')
  assert.match(usageText({prompt_cache_hit_tokens: 4}), /缓存命中 4/)
})

import { batchChunks, combineRows, refreshTail } from './src/stream.ts'
import { connectEvents } from './src/events.ts'

test('按 ID 合并页面，保留最新状态并限制缓存', () => {
  const rows = Array.from({length: 330}, (_, i) => ({ id: String(i) }))
  const recent = combineRows(rows, [{id: '329', status: 'done'}])
  assert.equal(recent.length, 300)
  assert.equal(recent[0].id, '30')
  assert.equal(recent.at(-1).status, 'done')
  const older = combineRows(rows.slice(0, 40), recent, true)
  assert.equal(older.length, 330)
  assert.equal(older.at(-1).id, '329')
  assert.equal(older.at(-1).status, 'done')
})

test('重连时保留已加载页面，补齐终稿，优先采用请求期间的事件', () => {
  const history = Array.from({ length: 350 }, (_, i) => ({ id: String(i), created_at: i }))
  const page = [{ id: '348', created_at: 348, content: '终稿' }, { id: '349', created_at: 349, content: '过时' }, { id: '350', created_at: 350 }]
  const rows = refreshTail(history, page, new Set(['349']))
  assert.equal(rows.length, 351)
  assert.equal(rows[0], history[0])
  assert.equal(rows[348].content, '终稿')
  assert.equal(rows[349], history[349])
  assert.equal(rows[350], page[2])
})

test('75ms 分片合并、终稿刷新与取消', async () => {
  const values = []
  const batch = batchChunks((id, text) => values.push([id, text]))
  batch.push('a', '甲')
  batch.push('b', '乙')
  batch.push('a', '丙')
  assert.deepEqual(values, [])
  await new Promise(resolve => setTimeout(resolve, 100))
  assert.deepEqual(values, [['a', '甲丙'], ['b', '乙']])
  batch.push('a', '末尾')
  batch.flush()
  batch.push('a', '取消')
  batch.cancel()
  await new Promise(resolve => setTimeout(resolve, 100))
  assert.equal(values.length, 3)
  assert.equal(values.at(-1)[1], '末尾')
})

test('断网、后台恢复携带游标，去重并释放监听', async t => {
  const streams = []
  class Source extends EventTarget {
    constructor(url) { super(); this.url = url; streams.push(this) }
    close() { this.closed = true }
  }
  const browser = Object.assign(new EventTarget(), { setTimeout })
  const page = new EventTarget()
  const network = { onLine: true }
  for (const [key, value] of Object.entries({window: browser, document: page, navigator: network, EventSource: Source})) {
    const original = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, {value, configurable: true})
    t.after(() => original ? Object.defineProperty(globalThis, key, original) : delete globalThis[key])
  }
  const events = connectEvents('/events')
  const received = []
  events.addEventListener('message', e => received.push(e.lastEventId))
  await new Promise(resolve => setTimeout(resolve, 5))
  const send = (s, id) => s.dispatchEvent(new MessageEvent('message', {lastEventId: id}))
  send(streams[0], '1')
  network.onLine = false
  browser.dispatchEvent(new Event('offline'))
  assert.ok(streams[0].closed)
  network.onLine = true
  browser.dispatchEvent(new Event('online'))
  assert.equal(streams[1].url, '/events?after=1')
  send(streams[1], '1')
  send(streams[1], '2')
  assert.deepEqual(received, ['1', '2'])
  send(streams[1], '')
  page.hidden = true
  page.dispatchEvent(new Event('visibilitychange'))
  page.hidden = false
  page.dispatchEvent(new Event('visibilitychange'))
  assert.equal(streams[2].url, '/events?after=2')
  events.close()
  browser.dispatchEvent(new Event('online'))
  send(streams[2], '3')
  assert.equal(streams.length, 3)
  assert.deepEqual(received, ['1', '2', ''])
})
