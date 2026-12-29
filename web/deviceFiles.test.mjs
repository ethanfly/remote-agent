import test from 'node:test'
import assert from 'node:assert/strict'
import {
  classifyRemoteFile,
  cleanRemotePath,
  extractLinkDestination,
  extractRemoteFileRefs,
  matchMarkdownImageAt,
  matchMarkdownLinkAt,
  mimeForFileName,
} from './src/deviceFiles.ts'

test('cleanRemotePath handles file://, percent encoding, angle brackets, escapes and Windows backslashes', () => {
  assert.equal(cleanRemotePath('file:///root/%E5%8D%A1%E8%A1%A8%201.png'), '/root/卡表 1.png')
  assert.equal(cleanRemotePath('file:///C:/Users/Admin/a.png'), 'C:/Users/Admin/a.png')
  assert.equal(cleanRemotePath('<C:\\Users\\Admin\\a.png>'), 'C:\\Users\\Admin\\a.png')
  assert.equal(cleanRemotePath('C:\\Users\\Admin\\test.png'), 'C:\\Users\\Admin\\test.png')
  assert.equal(cleanRemotePath('" /root/a_b.png "'), '/root/a_b.png')
  assert.equal(extractLinkDestination('  <a b.png>  '), 'a b.png')
  assert.equal(extractLinkDestination('foo.png "title"'), 'foo.png')
})

test('markdown image/link parser supports Chinese paths, spaces and parentheses', () => {
  const line1 = '![密勒顿电友Box卡表图](/root/密勒顿电友Box_60张卡表.png)'
  const m1 = matchMarkdownImageAt(line1)
  assert.deepEqual(m1, { alt: '密勒顿电友Box卡表图', dest: '/root/密勒顿电友Box_60张卡表.png', length: line1.length })
  const line2 = '[下载高清原图（2220 × 3660）](/root/密勒顿电友Box_60张卡表.png)'
  const m2 = matchMarkdownLinkAt(line2)
  assert.equal(m2?.dest, '/root/密勒顿电友Box_60张卡表.png')
  assert.equal(m2?.length, line2.length)
  assert.equal(matchMarkdownLinkAt('[a](C:\\my docs\\报告(1).pdf)')?.dest, 'C:\\my docs\\报告(1).pdf')
  assert.equal(matchMarkdownImageAt('![x](https://a.com/x.png)')?.dest, 'https://a.com/x.png')
})

test('classifyRemoteFile separates device and sandbox targets and rejects web urls', () => {
  const d = classifyRemoteFile('/root/a.png', { sessionTarget: 'device' })
  assert.equal(d?.kind, 'device')
  assert.equal(d?.isImage, true)
  assert.equal(d?.name, 'a.png')

  const s1 = classifyRemoteFile('report.pdf', { sessionTarget: 'sandbox' })
  assert.equal(s1?.kind, 'sandbox')
  const s2 = classifyRemoteFile('/fhdata/workspace/sess_1/a.png', { sessionTarget: 'device' })
  assert.equal(s2?.kind, 'sandbox')
  const w = classifyRemoteFile('C:\\out\\a.png', { sessionTarget: 'sandbox' })
  assert.equal(w?.kind, 'device')

  assert.equal(classifyRemoteFile('https://example.com/x.png'), null)
  assert.equal(classifyRemoteFile('mailto:a@b.com'), null)
  assert.equal(classifyRemoteFile('/api/v1/sessions'), null)
  assert.equal(classifyRemoteFile('/'), null)
  assert.equal(mimeForFileName('a.png'), 'image/png')
})

test('extractRemoteFileRefs separates inline links from extra inline-code/bare paths, skips code fences', () => {
  const md = [
    '![图](/root/已链接.png)',
    '另有文件 `/root/代码提到.zip` 与裸路径 /tmp/out.pdf。',
    '网页链接 [网站](https://example.com/a.png) 不算。',
    '```python',
    'p = "/root/代码块里的假路径.png"',
    '```',
  ].join('\n')
  const { linked, extra } = extractRemoteFileRefs(md, { sessionTarget: 'device' })
  assert.deepEqual(linked.map(x => x.path), ['/root/已链接.png'])
  const paths = extra.map(x => x.path).sort()
  assert.deepEqual(paths, ['/root/代码提到.zip', '/tmp/out.pdf'])
})
