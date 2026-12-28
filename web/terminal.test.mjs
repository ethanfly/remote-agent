import test from 'node:test'
import assert from 'node:assert/strict'
import { analysisDraft } from './src/terminalSelection.ts'

test('仅提取选区，拒绝空、越界、过长及私钥输出', () => {
  assert.ok(analysisDraft('前错误后', '错误').endsWith('"错误"'))
  for (const value of ['', ' ', 'x'.repeat(4097), '-----BEGIN RSA PRIVATE KEY-----']) {
    assert.equal(analysisDraft(value, value), '')
  }
  assert.equal(analysisDraft('abc', '其他'), '')
})

test('过滤终端颜色、授权头与常见密钥', () => {
  const output = '\x1b[32m失败\x1b[0m\nAuthorization: Bearer sample\nAPI_KEY=sample\n{"password":"sample"}'
  const draft = analysisDraft(output, output)
  assert.match(draft, /失败/)
  assert.doesNotMatch(draft, /sample|32m/)
})

test('同名选区按实际偏移识别敏感行，跨行选取保留普通报错', () => {
  const output = 'sample\nAPI_\x1b[31mKEY=sample\nfailed\npassword=example'
  assert.match(analysisDraft(output, 'sample', 0), /sample/)
  assert.doesNotMatch(analysisDraft(output, 'sample', output.lastIndexOf('sample')), /sample/)
  const draft = analysisDraft(output, 'ample\nfailed\npassword=exa')
  assert.match(draft, /failed/)
  assert.doesNotMatch(draft, /ample|exa/)
  assert.equal(analysisDraft(output, 'sample', 2), '')
})
