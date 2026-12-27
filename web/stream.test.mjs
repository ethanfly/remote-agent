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
