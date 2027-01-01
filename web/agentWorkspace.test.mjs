import test from 'node:test'
import assert from 'node:assert/strict'
import {
  appendDraft, closeTab, draftQuote, fileNameAllowed, focusTab, groupHistory, handoffDraft,
  maxPromptBytes, openTab, projectSession, promptBytes, readOnlyReason, sessionTitle, tabLimit,
  updateTab, workingPath, workspace,
} from './src/agentWorkspace.ts'
import { filterSearchEntries, haystackOf, markParts, sortSearchEntries } from './src/kettu/global-search.ts'
import { queryWords } from './src/kettu/search-fold.ts'
import { formatInboxTime } from './src/kettu/time-format.ts'

const item = (id, Project, Meta = {}) => ({ ID: id.repeat(64), Title: `session ${id}`, Project, Meta })
const current = w => w.tabs.find(t => t.key === w.focus)

test('按完整项目路径分组，置顶只显示一次，重名目录可区分', () => {
  const a = item('a', 'C:\\work\\ui', { Alias: '修复列表', Pinned: true })
  const b = item('b', 'C:\\work\\ui'), c = item('c', 'D:\\ui'), d = item('d', 'C:\\work\\ui')
  const groups = groupHistory([b, a, c, d, item('e', '/dev/svc/')])
  assert.deepEqual(groups.map(g => g.name), ['置顶', 'C:\\work\\ui', 'D:\\ui', 'svc'])
  assert.deepEqual(groups[0].items, [a])
  assert.deepEqual(groups[1].items, [b, d])
  assert.equal(sessionTitle(a), '修复列表')
  assert.equal(formatInboxTime(1, 'zh-CN', 2 * 60_000 + 1), '2 分钟')
})

test('分屏内切换焦点不交换左右，替换一侧保留另一侧草稿和运行状态', () => {
  const root = '/repo'
  let w = workspace('codex', root)
  const first = w.focus
  w = updateTab(w, first, { draft: 'left', running: true, status: '等待设备确认' })
  w = openTab(w, { provider: 'claude', root, draft: 'right', beside: true })
  const second = w.focus
  w = focusTab(w, first)
  assert.deepEqual([w.left, w.right], [first, second])
  assert.equal(closeTab(w, first), w)
  w = openTab(w, { provider: 'codex', root, item: item('a', root) })
  assert.deepEqual([w.left, w.right], [w.focus, second])
  w = closeTab(w, w.focus)
  assert.deepEqual([w.left, w.right, current(w).draft], [second, undefined, 'right'])
  w = closeTab(w, second)
  assert.equal(current(w).draft, 'left')
  assert.equal(current(w).status, '等待设备确认')
  w = closeTab(updateTab(w, first, { running: false }), first)
  assert.equal(w.tabs.length, 1)
  assert.notEqual(w.focus, first)
  assert.equal(current(w).draft, '')
})

test('会话转为正式 ID 后保留标签，可在相同目录重新新建，重复打开历史不会复制', () => {
  let w = workspace('pi', '/work')
  const key = w.focus, history = item('b', '/work')
  w = openTab(w, { provider: 'pi', root: '/work' })
  assert.equal(w.tabs.length, 1)
  w = updateTab(w, key, { session: history.ID, title: '项目检查' })
  w = openTab(w, { provider: 'pi', root: '/work' })
  assert.notEqual(w.focus, key)
  w = openTab(w, { provider: 'pi', root: '/ignored', item: history })
  assert.equal(w.focus, key)
  assert.equal(updateTab(w, key, { root: '/other' }), w)
  assert.equal(w.tabs.length, 2)
})

test('完成前从历史打开相同会话，去重时保留两边新写的草稿', () => {
  let w = workspace('pi', '/work')
  const key = w.focus, history = item('c', '/work')
  w = updateTab(w, key, { draft: 'first' })
  w = openTab(w, { provider: 'pi', root: '/work', item: history, beside: true })
  w = updateTab(w, w.focus, { draft: 'second' })
  w = updateTab(w, key, { session: history.ID })
  assert.equal(w.tabs.length, 1)
  assert.equal(w.right, undefined)
  assert.equal(current(w).session, history.ID)
  assert.equal(current(w).draft, 'first\n\nsecond')
})

test('同一目录仅保留一个未完成的新对话，路径前缀冲突仍可继续编辑', () => {
  let w = workspace('claude', '/work')
  w = openTab(w, { provider: 'claude', root: '/other', draft: '未发送' })
  w = updateTab(w, w.focus, { root: '/work' })
  assert.equal(current(w).root, '')
  assert.equal(current(w).conflictingRoot, '/work')
  w = updateTab(w, w.focus, { root: '/work/ui' })
  assert.equal(current(w).root, '/work/ui')
  assert.equal(current(w).conflictingRoot, undefined)
  assert.equal(current(w).draft, '未发送')
  w = updateTab(w, w.focus, { running: true })
  assert.equal(updateTab(w, w.focus, { root: '/new' }), w)
})

test('原新对话关闭、换目录或取得会话 ID 后仅解除一个草稿的冲突', () => {
  let w = workspace('codex', 'D:/work')
  const first = w.focus
  for (const root of ['D:/two', 'D:/three']) {
    w = openTab(w, {provider: 'codex', root, draft: root})
    w = updateTab(w, w.focus, {root:'d:/WORK/'})
  }
  for (const next of [closeTab(w, first), updateTab(w, first, {root:'D:/other'}), updateTab(w, first, {session:'a'.repeat(64)})]) {
    const [second, third] = next.tabs.slice(-2)
    assert.equal(second.root, 'd:/WORK/')
    assert.equal(second.draft, 'D:/two')
    assert.equal(third.conflictingRoot, 'd:/WORK/')
    assert.equal(current(closeTab(next, second.key)).root, 'd:/WORK/')
  }
})

test('新对话忽略 Windows 大小写和分隔符差异，保留原路径与草稿，Linux 区分大小写', () => {
  let w = workspace('claude', 'D:\\Repo')
  w = updateTab(w, w.focus, { draft: '进行中的草稿' })
  w = openTab(w, { provider: 'claude', root: 'd:/repo/./' })
  assert.equal(w.tabs.length, 1)
  assert.equal(current(w).draft, '进行中的草稿')
  assert.equal(current(w).root, 'D:\\Repo')
  w = openTab(w, { provider: 'claude', root: '/Repo' })
  w = openTab(w, { provider: 'claude', root: '/repo' })
  w = openTab(w, { provider: 'claude', root: '/repo/' })
  assert.equal(w.tabs.length, 3)
  assert.equal(current(updateTab(w, w.focus, {root:'D:/REPO/'})).conflictingRoot, 'D:/REPO/')
})

test('最多六个会话，超出上限不丢草稿，仍可切回已有项', () => {
  let w = workspace('codex', '/0')
  for (let i = 1; i < tabLimit; i++) w = openTab(w, { provider: 'codex', root: `/${i}`, draft: String(i) })
  const before = w
  w = openTab(w, { provider: 'claude', root: '/extra' })
  assert.equal(tabLimit, 6)
  assert.equal(w.tabs, before.tabs)
  assert.equal(w.focus, before.focus)
  assert.match(w.notice, /6/)
  w = openTab(w, { provider: 'codex', root: '/2' })
  assert.equal(current(w).draft, '2')
  assert.equal(w.notice, undefined)
})

test('交接只追加可编辑引用，保留原草稿，拒绝写入运行中的新会话', () => {
  let w = workspace('codex', '/repo')
  const target = { provider: 'claude', root: '/repo', beside: true }
  const quote = handoffDraft('codex', '  第一项\r\n\r\n\r\n第二项  ')
  assert.match(quote, /Codex.*仅作参考/)
  assert.ok(quote.endsWith('> 第一项\n>\n> 第二项'))
  w = openTab(w, { ...target, draft: '原计划' })
  w = openTab(w, { ...target, draft: quote })
  assert.equal(current(w).draft, appendDraft('原计划', quote))
  assert.equal(current(w).running, false)
  w = updateTab(w, w.focus, { running: true })
  const denied = openTab(w, { ...target, draft: '不可覆盖' })
  assert.equal(denied.tabs, w.tabs)
  assert.match(denied.notice, /交接/)
})

test('UTF-8 字节上限保留多字节字符边界，并提示截断', () => {
  const long = '👩中文'.repeat(1200)
  assert.equal(promptBytes(long), 12000)
  const text = draftQuote(long)
  assert.ok(!text.includes('�') && text.endsWith('[引用已截断]'))
  assert.ok(promptBytes(handoffDraft('claude', long)) < maxPromptBytes)
  assert.equal(maxPromptBytes, 8000)
})

test('历史的 * 不用于执行、交接或 Git；文件列表仅接受单个子项名', () => {
  for (const p of ['D:\\项目', '/', '/opt/a', 'C:/work']) assert.ok(workingPath(p), p)
  for (const p of ['*', '', 'abc', 'C:relative', 'D:\\..\\x', '/tmp/../foo', '/tmp/*', '/user\n', '\\\\host\\share\\repo', '//host/share', 'C:/bad. ', 'D:/foo:stream']) assert.ok(!workingPath(p), p)
  assert.ok(!workingPath('/opt/a', 'windows'))
  assert.ok(!workingPath('C:\\work', 'linux'))
  const w = workspace('claude', '*')
  assert.equal(current(w).root, '')
  const invalid = updateTab(w, w.focus, { root: '*' })
  assert.equal(current(closeTab(invalid, invalid.focus)).root, '')
  assert.ok(openTab(w, { provider: 'codex', root: '*', draft: '引用' }).notice)
  for (const name of ['.', '.. ', ' ', '/abc', 'C:foo', 'a/b', 'a\\b', 'a\0b', 'a\nb']) assert.ok(!fileNameAllowed(name), name)
  for (const name of ['中文.txt', 'a b.js', '.gitignore']) assert.ok(fileNameAllowed(name))
})

test('只读限制区分本地标记和原生归档，Git 只使用本人同设备同目录的非沙箱会话', () => {
  assert.ok(readOnlyReason(false))
  for (const flag of ['ReadOnly', 'Archived', 'Partial']) assert.ok(readOnlyReason(true, { [flag]: true }))
  assert.equal(readOnlyReason(true, { Meta: { Archived: true } }), '')
  const device = { owner_id: 'owner', id: 'pc', capabilities: ['fs.project_read'] }
  const cs = { device_id: 'pc', user_id: 'owner', id: 'allowed', project: { Root: '/work' } }
  const others = [{ user_id: 'other' }, { device_id: 'remote' }, { project: { Root: '/work/ui' } }, { bash_target: 'sandbox' }]
    .map(o => ({ ...cs, id: 'denied', ...o }))
  assert.equal(projectSession(device, '/work', others), undefined)
  assert.equal(projectSession(device, '/work', [...others, cs]), 'allowed')
  assert.equal(projectSession({ ...device, capabilities: [] }, '/work', [cs]), undefined)
  assert.equal(projectSession(device, '*', [{ ...cs, project: { Root: '*' } }]), undefined)
})

test('快速切换按完整标题、部分标题、摘要和时间排序，高亮保留原始字符', () => {
  const entry = (title, at, hint = '') => ({ title, at, haystack: haystackOf(title, hint) })
  const entries = [entry('摘要', 20, 'Cafe'), entry('Café', 1), entry('旧 cafe', 3), entry('新 Cafe', 9), entry('其他', 12)]
  const words = queryWords(' CaFE ')
  const hits = sortSearchEntries(filterSearchEntries(entries, words), 'CaFE', words)
  assert.deepEqual(hits.map(e => e.title), ['Café', '新 Cafe', '旧 cafe', '摘要'])
  assert.deepEqual(markParts('✨ Cafe\u0301 项目', words), [
    { text: '✨ ', match: false }, { text: 'Cafe\u0301', match: true }, { text: ' 项目', match: false },
  ])
  assert.equal(filterSearchEntries(entries, queryWords('新 cafe')).length, 1)
})
