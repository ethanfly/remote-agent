import test from 'node:test'
import assert from 'node:assert/strict'
import {
  describeToolCall,
  extractToolDiff,
  formatToolDuration,
  looksLikeUnifiedDiff,
  parseDiff,
  redactSecrets,
  safeArgsSummary,
  safeText,
  sanitizeUrl,
} from './src/toolDisplay.ts'

test('FreeHand 浏览器命令识别为紧凑中文动作并隐藏输入内容', () => {
  const open = describeToolCall('shell.exec', { command: '/tmp/agent-browser open https://example.com' })
  assert.equal(open.kind, 'browser')
  assert.equal(open.icon, 'browser')
  assert.equal(open.action, '打开网页')
  assert.equal(open.target, 'https://example.com')

  const script = 'document.title + localStorage.getItem("token")'
  const evaluated = describeToolCall('shell.exec', { command: `/tmp/agent-browser eval '${script}' 2>&1` })
  assert.equal(evaluated.kind, 'browser')
  assert.equal(evaluated.action, '执行页面脚本')
  assert.equal(evaluated.target, '')
  assert.equal(evaluated.meta, `脚本 ${script.length} 字符`)
  assert.doesNotMatch(JSON.stringify(evaluated), /localStorage|document/)

  const clicked = describeToolCall('shell.exec', { command: '/tmp/agent-browser click @e12' })
  assert.equal(clicked.action, '点击元素')
  assert.equal(clicked.target, '@e12')
  assert.equal(clicked.icon, 'mouse')

  const filled = describeToolCall('shell.exec', { command: '/tmp/agent-browser fill @e3 "hunter2-secret"' })
  assert.equal(filled.action, '填写输入框')
  assert.equal(filled.target, '@e3')
  assert.equal(filled.meta, '输入 14 字符')
  assert.doesNotMatch(JSON.stringify(filled), /hunter2/)

  const snapshot = describeToolCall('shell.exec', { command: '/tmp/agent-browser snapshot -i' })
  assert.equal(snapshot.action, '获取页面快照')
  assert.equal(snapshot.target, '交互元素')

  const titled = describeToolCall('shell.exec', { command: 'npx -y agent-browser --session work get title' })
  assert.equal(titled.action, '读取页面标题')
  const shot = describeToolCall('shell.exec', { command: '/tmp/agent-browser screenshot /tmp/page.png' })
  assert.equal(shot.action, '截取页面截图')
  assert.equal(shot.icon, 'camera')
  assert.equal(shot.target, '/tmp/page.png')
  const pressed = describeToolCall('shell.exec', { command: '/tmp/agent-browser press Enter' })
  assert.equal(pressed.action, '按下按键')
  assert.equal(pressed.target, 'Enter')
  const scrolled = describeToolCall('shell.exec', { command: '/tmp/agent-browser scroll down 500' })
  assert.equal(scrolled.action, '滚动页面')
  assert.equal(scrolled.target, 'down 500px')

  const selected = describeToolCall('shell.exec', { command: 'agent-browser select @e1 secret-option' })
  assert.equal(selected.action, '选择选项')
  assert.equal(selected.target, '@e1')
  assert.doesNotMatch(JSON.stringify(selected), /secret-option/)

  const auth = describeToolCall('shell.exec', { command: 'agent-browser auth login user:hunter2' })
  assert.equal(auth.action, '保存登录凭据')
  assert.equal(auth.target, 'login')
  assert.doesNotMatch(JSON.stringify(auth), /user|hunter2/)

  const unknown = describeToolCall('shell.exec', { command: '/tmp/agent-browser frobnicate @e1 secret-value' })
  assert.equal(unknown.action, '浏览器操作')
  assert.equal(unknown.target, 'frobnicate')
  assert.doesNotMatch(JSON.stringify(unknown), /@e1|secret-value/)
})

test('浏览器 URL 去凭据并遮蔽敏感查询参数', () => {
  const opened = describeToolCall('shell.exec', {
    command: '/tmp/agent-browser open "https://user:pass@example.com/login?token=abc123&tab=2#form"',
  })
  assert.equal(opened.action, '打开网页')
  assert.equal(opened.target, 'https://example.com/login?token=<已隐藏>&tab=2#form')
  assert.doesNotMatch(JSON.stringify(opened), /pass|abc123/)

  assert.equal(sanitizeUrl('https://user:pass@example.com/'), 'https://example.com')
  assert.equal(sanitizeUrl('https://example.com/a?api_key=k&page=2'), 'https://example.com/a?api_key=<已隐藏>&page=2')
  assert.equal(sanitizeUrl("'https://example.com/x?token=t1'"), 'https://example.com/x?token=<已隐藏>')
  assert.doesNotMatch(sanitizeUrl('https://example.com/?password=pw&x=1'), /pw/)
  assert.ok(sanitizeUrl('https://example.com/?a=' + 'x'.repeat(300)).length <= 160)
})

test('复杂或可疑 shell 命令保守回退为执行命令', () => {
  const complex = [
    '/tmp/agent-browser open https://example.com | head -c 100',
    'cd /tmp && /tmp/agent-browser open https://example.com',
    '/tmp/agent-browser open https://example.com && /tmp/agent-browser eval "1"',
    'echo hi > out.txt',
    'cat $SECRET_FILE',
    'cat "unclosed.txt',
    'python -c "print(1)"',
    'rm -rf build',
    'find . -name "*.log" -delete',
    'sed -i "s/a/b/" file.txt',
    'cat C:\\work\\a.txt',
    'echo one\necho two',
    'cat $(pwd)/a.txt',
  ]
  for (const command of complex) {
    const view = describeToolCall('shell.exec', { command })
    assert.equal(view.kind, 'shell', command)
    assert.equal(view.action, '执行命令', command)
    assert.equal(view.icon, 'terminal', command)
    assert.ok(view.target.length > 0, command)
  }
  const pipeline = describeToolCall('shell.exec', { command: 'ls | wc -l' })
  assert.equal(pipeline.action, '执行命令')
  assert.equal(pipeline.target, 'ls | wc -l')
  for (const command of ['cd app && agent-browser fill @e1 private-value', 'agent-browser eval "private-value" | head']) {
    const summary = describeToolCall('shell.exec', {command})
    assert.equal(summary.action, '执行命令')
    assert.doesNotMatch(JSON.stringify(summary), /private-value/)
  }

  const withCwd = describeToolCall('shell.exec', { command: 'rm -rf build', cwd: 'D:\\work\\app' })
  assert.equal(withCwd.meta, '@ D:\\work\\app')
})

test('常见读文件、搜索、构建与 git 命令可保守识别', () => {
  const read = describeToolCall('shell.exec', { command: 'cat src/App.tsx' })
  assert.deepEqual([read.action, read.target, read.icon], ['读取文件', 'src/App.tsx', 'file'])

  assert.equal(describeToolCall('shell.exec', { command: 'head -n 20 README.md' }).meta, '前 20 行')
  const tail = describeToolCall('shell.exec', { command: 'tail -5 app.log' })
  assert.deepEqual([tail.action, tail.target, tail.meta], ['读取文件', 'app.log', '末尾 5 行'])
  const sed = describeToolCall('shell.exec', { command: "sed -n '10,30p' src/a.go" })
  assert.deepEqual([sed.action, sed.target, sed.meta], ['读取文件', 'src/a.go', '第 10–30 行'])
  assert.equal(describeToolCall('shell.exec', { command: "cat 'a b.txt'" }).target, 'a b.txt')

  const ls = describeToolCall('shell.exec', { command: 'ls -la src' })
  assert.deepEqual([ls.action, ls.target, ls.icon], ['查看目录', 'src', 'folder'])

  const rg = describeToolCall('shell.exec', { command: 'rg -n "TODO" src' })
  assert.deepEqual([rg.action, rg.target, rg.meta, rg.icon], ['搜索内容', 'TODO', '在 src', 'search'])
  const grep = describeToolCall('shell.exec', { command: 'grep -rn "a|b" src' })
  assert.deepEqual([grep.action, grep.target, grep.meta], ['搜索内容', 'a|b', '在 src'])
  const find = describeToolCall('shell.exec', { command: 'find src -name "*.go" -type f' })
  assert.deepEqual([find.action, find.target, find.meta], ['查找文件', '*.go', '在 src · 仅文件'])

  const goTest = describeToolCall('shell.exec', { command: 'go test -run TestFoo ./...' })
  assert.deepEqual([goTest.action, goTest.target, goTest.meta], ['运行测试', './...', '匹配 TestFoo'])
  const goBuild = describeToolCall('shell.exec', { command: 'go build -o bin/app ./cmd/app' })
  assert.deepEqual([goBuild.action, goBuild.target, goBuild.meta], ['构建项目', './cmd/app', '输出 bin/app'])
  const goBuildCwd = describeToolCall('shell.exec', { command: 'go build ./...', cwd: '/repo' })
  assert.equal(goBuildCwd.meta, '@ /repo')

  assert.deepEqual(
    ['npm run build', 'pnpm build', 'vite build'].map((command) => describeToolCall('shell.exec', { command }).action),
    ['构建前端', '构建前端', '构建前端'],
  )
  assert.equal(describeToolCall('shell.exec', { command: 'npm test' }).action, '运行测试')
  assert.equal(describeToolCall('shell.exec', { command: 'npx tsc --noEmit' }).action, '类型检查')
  assert.equal(describeToolCall('shell.exec', { command: 'npm run dev' }).action, '启动开发服务')
  const custom = describeToolCall('shell.exec', { command: 'npm run seed-db' })
  assert.deepEqual([custom.action, custom.target], ['运行脚本', 'seed-db'])
  const pytest = describeToolCall('shell.exec', { command: 'python -m pytest -q tests/' })
  assert.deepEqual([pytest.action, pytest.target], ['运行测试', 'tests/'])

  const status = describeToolCall('shell.exec', { command: 'git status' })
  assert.equal(status.action, '查看变更')
  const diff = describeToolCall('shell.exec', { command: 'git diff src/a.ts' })
  assert.deepEqual([diff.action, diff.target], ['查看差异', 'src/a.ts'])
  assert.equal(describeToolCall('shell.exec', { command: 'git log -5 --oneline' }).action, '查看提交历史')
  const add = describeToolCall('shell.exec', { command: 'git add -A' })
  assert.deepEqual([add.action, add.target], ['暂存变更', '全部变更'])
  const checkout = describeToolCall('shell.exec', { command: 'git checkout -b feat/x' })
  assert.deepEqual([checkout.action, checkout.target], ['切换分支', 'feat/x'])
  const push = describeToolCall('shell.exec', { command: 'git push origin main' })
  assert.deepEqual([push.action, push.target], ['推送代码', 'origin main'])

  const ps = describeToolCall('shell.exec', { command: 'Get-Content -Path C:/work/a.txt -TotalCount 5' })
  assert.deepEqual([ps.action, ps.target, ps.meta], ['读取文件', 'C:/work/a.txt', '前 5 行'])
})

test('摘要遮蔽密钥、长数据和超长命令', () => {
  const auth = describeToolCall('shell.exec', {
    command: 'curl -H "Authorization: Bearer sk-abcdefghijklmnop1234" "https://x.com/a?api_key=supersecret&page=2"',
  })
  assert.equal(auth.action, '执行命令')
  assert.doesNotMatch(JSON.stringify(auth), /sk-abc|supersecret/)
  assert.match(auth.target, /page=2/)
  assert.match(auth.target, /Bearer <已隐藏>/)

  for (const command of [
    'export API_KEY=supersecret FOO=bar',
    "echo '{\"password\": \"my secret\", \"token\": \"abc\"}'",
    'mysql --password hunter2',
    'curl https://user:pass@example.com/a',
    'curl -H "Cookie: session=abc123; theme=dark" https://example.com',
  ]) {
    const view = describeToolCall('shell.exec', { command })
    assert.equal(view.action, '执行命令', command)
    assert.doesNotMatch(JSON.stringify(view), /supersecret|my secret|hunter2|:pass@|abc123/, command)
  }

  const jwt = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc123def456'
  assert.doesNotMatch(redactSecrets(`token ${jwt}`), /eyJ|abc123/)
  assert.doesNotMatch(redactSecrets('curl --password "my secret"'), /my secret/)
  assert.doesNotMatch(redactSecrets('Authorization: Basic dXNlcjpwYXNz'), /dXNlcjpwYXNz/)
  assert.equal(redactSecrets('Authorization: Bearer sample'), 'Authorization: Bearer <已隐藏>')
  assert.match(redactSecrets('max_tokens=4096 token_count=3'), /max_tokens=4096 token_count=3/)

  const b64 = 'A'.repeat(450)
  const longData = describeToolCall('shell.exec', { command: `cat ${b64}` })
  assert.equal(longData.action, '读取文件')
  assert.match(longData.target, /base64 数据已折叠，共 450 字符/)
  assert.ok(!longData.target.includes('A'.repeat(40)))

  const longCommand = `echo ${'x'.repeat(300)}`
  const longView = describeToolCall('shell.exec', { command: longCommand })
  assert.ok(longView.target.length <= 180)
  assert.ok(longView.target.endsWith('…'))

  assert.equal(safeText('  a\n\tb  '), 'a b')
  assert.equal(safeText(undefined), '')
})

test('fs.* 实际工具的动作、目标与次要信息', () => {
  const read = describeToolCall('fs.read', { path: 'src/App.tsx', offset: 10, limit: 50 })
  assert.deepEqual(read, { kind: 'file', icon: 'file', action: '读取文件', target: 'src/App.tsx', meta: '第 10–59 行' })
  assert.equal(describeToolCall('fs.read', { path: 'a.txt', limit: 40 }).meta, '前 40 行')
  assert.equal(describeToolCall('fs.read', { path: 'a.txt', offset: 8 }).meta, '第 8 行起')
  assert.equal(describeToolCall('fs.read', { path: 'a.txt' }).meta, '')

  const binaryRead = describeToolCall('fs.read_base64', { path: 'a.bin', length: 1024 })
  assert.deepEqual([binaryRead.action, binaryRead.target, binaryRead.meta], ['读取文件', 'a.bin', '二进制 · 1024 字节'])

  const write = describeToolCall('fs.write', { path: 'src/a.ts', content: 'hello' })
  assert.deepEqual([write.icon, write.action, write.target, write.meta], ['edit', '写入文件', 'src/a.ts', '5 字符'])
  assert.equal(describeToolCall('fs.write_base64', { path: 'a.png', overwrite: true }).meta, '二进制 · 覆盖')
  assert.equal(describeToolCall('fs.write_base64', { path: 'a.png', append: true }).meta, '二进制 · 追加')

  const edit = describeToolCall('fs.edit', { path: 'src/a.ts', old_string: 'a', new_string: 'b', replace_all: true })
  assert.deepEqual([edit.action, edit.target, edit.meta], ['编辑文件', 'src/a.ts', '全部替换'])

  const listDefault = describeToolCall('fs.list', {})
  assert.deepEqual([listDefault.icon, listDefault.action, listDefault.target], ['folder', '查看目录', '默认目录'])
  assert.equal(describeToolCall('fs.list', { path: 'src', max_depth: 2 }).meta, '深度 2')

  const mkdir = describeToolCall('fs.mkdir', { path: 'docs/new' })
  assert.deepEqual([mkdir.icon, mkdir.action, mkdir.target], ['folder-plus', '创建目录', 'docs/new'])
  const rename = describeToolCall('fs.rename', { path: 'a.ts', new_path: 'b.ts' })
  assert.deepEqual([rename.action, rename.target], ['重命名', 'a.ts → b.ts'])
  const remove = describeToolCall('fs.remove', { path: 'build', recursive: true })
  assert.deepEqual([remove.icon, remove.action, remove.target, remove.meta], ['trash', '删除文件', 'build', '包含子目录'])

  assert.deepEqual(
    ['tree', 'search', 'open', 'history', 'diff'].map((action) => describeToolCall('fs.project_read', { action, path: 'src/a.ts', pattern: 'needle' }).action),
    ['查看目录', '搜索内容', '读取文件', '查看修改历史', '查看文件差异'],
  )
  const projectSearch = describeToolCall('fs.project_read', { action: 'search', path: 'src', pattern: 'needle' })
  assert.deepEqual([projectSearch.target, projectSearch.meta], ['needle', '在 src'])
  const save = describeToolCall('fs.project_change', { action: 'save', path: 'src/a.ts' })
  assert.deepEqual([save.icon, save.action, save.target], ['edit', '保存文件', 'src/a.ts'])
  assert.equal(describeToolCall('fs.future', { path: 'x' }).action, '文件操作')
})

test('search.* 与 MCP 工具识别并脱敏', () => {
  const glob = describeToolCall('search.glob', { pattern: '**/*.go', path: 'internal' })
  assert.deepEqual(glob, { kind: 'search', icon: 'search', action: '查找文件', target: '**/*.go', meta: '在 internal' })
  assert.equal(describeToolCall('search.glob', {}).target, '全部文件')
  const grep = describeToolCall('search.grep', { pattern: 'TODO', path: 'src', glob: '*.ts' })
  assert.deepEqual([grep.action, grep.target, grep.meta], ['搜索内容', 'TODO', '在 src · *.ts'])

  const mcp = describeToolCall('mcp.github.search_repositories', { query: 'remote agent', api_key: 'super-secret-token' })
  assert.deepEqual(mcp, { kind: 'mcp', icon: 'plug', action: '调用 MCP', target: 'github / search_repositories', meta: 'query=remote agent' })
  assert.doesNotMatch(JSON.stringify(mcp), /super-secret-token/)

  const dotted = describeToolCall('mcp.server.tool.with.dots', { q: 'hello' })
  assert.deepEqual([dotted.target, dotted.meta], ['server / tool.with.dots', 'q=hello'])
  const noMeta = describeToolCall('mcp.foo.bar', { password: 'hidden-value' })
  assert.equal(noMeta.meta, '')
  assert.doesNotMatch(JSON.stringify(noMeta), /hidden-value/)
})

test('screen.capture 与 input.control 摘要不泄露输入内容', () => {
  const primary = describeToolCall('screen.capture', {})
  assert.deepEqual(primary, { kind: 'screen', icon: 'camera', action: '截取屏幕', target: '主屏幕', meta: '' })
  assert.equal(describeToolCall('screen.capture', { all_monitors: true }).target, '全部屏幕')
  assert.equal(describeToolCall('screen.capture', { monitor_index: -1 }).target, '全部屏幕')
  assert.equal(describeToolCall('screen.capture', { monitor_index: 2 }).target, '显示器 2')

  const move = describeToolCall('input.control', { action: 'move', x: 120, y: 340 })
  assert.deepEqual([move.kind, move.action, move.target], ['input', '移动鼠标', '(120, 340)'])
  const click = describeToolCall('input.control', { action: 'click', button: 'right', x: 10.4, y: 20.6 })
  assert.deepEqual([click.action, click.target], ['点击鼠标', '右键 (10, 21)'])
  const wheel = describeToolCall('input.control', { action: 'wheel', delta: -3 })
  assert.deepEqual([wheel.action, wheel.target], ['滚动滚轮', '向下 3 格'])
  const key = describeToolCall('input.control', { action: 'key', key: 'Enter' })
  assert.deepEqual([key.icon, key.action, key.target], ['key', '按下按键', 'Enter'])
  const hotkey = describeToolCall('input.control', { action: 'hotkey', keys: ['ctrl', 'c'] })
  assert.deepEqual([hotkey.action, hotkey.target], ['按下组合键', 'ctrl + c'])

  const typed = describeToolCall('input.control', { action: 'type', text: 'p@ssw0rd-secret' })
  assert.deepEqual([typed.action, typed.target], ['输入文本', '15 个字符'])
  assert.doesNotMatch(JSON.stringify(typed), /p@ssw0rd/)

  const unknown = describeToolCall('input.control', { action: 'tap' })
  assert.deepEqual([unknown.action, unknown.target], ['控制远程输入', 'tap'])
})

test('未知工具的参数摘要经过脱敏并折叠大字段', () => {
  const view = describeToolCall('vendor.tool', {
    password: 'p',
    content: 'x'.repeat(500),
    content_base64: 'A'.repeat(500),
    n: 3,
    ok: true,
  })
  assert.equal(view.kind, 'other')
  assert.equal(view.icon, 'grid')
  assert.equal(view.action, '调用工具')
  assert.match(view.target, /password=<已隐藏>/)
  assert.match(view.target, /content=<500 字符>/)
  assert.match(view.target, /content_base64=<500 字符>/)
  assert.doesNotMatch(view.target, /xxxxx|AAAAA/)
  assert.equal(describeToolCall('vendor.tool', {}).target, '')

  const secrets = safeArgsSummary({ api_key: 'a1', access_token: 'b2', session_id: 'c3', key: 'd4', Authorization: 'e5' })
  assert.doesNotMatch(secrets, /a1|b2|c3|d4|e5/)
  assert.equal((secrets.match(/<已隐藏>/g) || []).length, 4)
  assert.ok(secrets.endsWith('+1'))
  assert.equal(safeArgsSummary(null), '')
  assert.equal(safeArgsSummary({}), '')
})

test('耗时按毫秒、秒、分钟格式化', () => {
  assert.equal(formatToolDuration(0, 100), '')
  assert.equal(formatToolDuration(undefined, 100), '')
  assert.equal(formatToolDuration(1000, 999), '')
  assert.equal(formatToolDuration(1000, 1012), '12 ms')
  assert.equal(formatToolDuration(1000, 1340), '340 ms')
  assert.equal(formatToolDuration(1000, 2234), '1.23 s')
  assert.equal(formatToolDuration(1000, 13456), '12.5 s')
  assert.equal(formatToolDuration(1000, 61000), '1 分 00 秒')
  assert.equal(formatToolDuration(1000, 125000), '2 分 04 秒')
})

test('真实 diff 仅从输出解析并按加减行统计', () => {
  const diff = [
    '--- a/src/a.ts',
    '+++ b/src/a.ts',
    '@@ -1,4 +1,5 @@',
    ' keep',
    '-old one',
    '-old two',
    '+new one',
    '+new two',
    '+new three',
    ' tail',
    '',
  ].join('\n')
  const parsed = extractToolDiff('fs.edit', JSON.stringify({ path: 'src/a.ts', replacements: 1, diff }))
  assert.ok(parsed)
  assert.equal(parsed.added, 3)
  assert.equal(parsed.removed, 2)
  assert.deepEqual(
    parsed.lines.map((line) => line.kind),
    ['meta', 'meta', 'hunk', 'ctx', 'del', 'del', 'add', 'add', 'add', 'ctx'],
  )
  assert.equal(parsed.lines[4].text, '-old one')

  assert.equal(extractToolDiff('fs.write', JSON.stringify({ diff })).added, 3)
  assert.equal(extractToolDiff('fs.write', JSON.stringify({ diff: '' })), null)
  assert.equal(extractToolDiff('fs.edit', 'not json'), null)
  // shell.exec output is never guessed as structured diff
  assert.equal(extractToolDiff('shell.exec', JSON.stringify({ stdout: diff, diff })), null)
  // project diff may be a JSON string or raw unified diff
  assert.equal(extractToolDiff('fs.project_read', JSON.stringify(diff)).removed, 2)
  assert.equal(extractToolDiff('fs.project_read', diff).added, 3)
  assert.equal(extractToolDiff('fs.project_read', JSON.stringify({ diff })).added, 3)

  // Inside a hunk, a removed line whose content begins with "-- " stays a deletion.
  const tricky = parseDiff('--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n--- old comment\n+++ added line\n')
  assert.deepEqual(tricky.lines.map((line) => line.kind), ['meta', 'meta', 'hunk', 'del', 'add'])
  assert.deepEqual([tricky.added, tricky.removed], [1, 1])

  // Multi-file git diffs reset header detection on each "diff --git" line.
  const multi = [
    'diff --git a/a b/a',
    '--- a/a',
    '+++ b/a',
    '@@ -1 +1 @@',
    '-x',
    '+y',
    'diff --git a/b b/b',
    '--- a/b',
    '+++ b/b',
    '@@ -1 +1 @@',
    '-z',
    '+w',
  ].join('\n')
  const multiParsed = parseDiff(multi)
  assert.deepEqual([multiParsed.added, multiParsed.removed], [2, 2])
  assert.deepEqual(
    multiParsed.lines.map((line) => line.kind),
    ['meta', 'meta', 'meta', 'hunk', 'del', 'add', 'meta', 'meta', 'meta', 'hunk', 'del', 'add'],
  )

  assert.equal(looksLikeUnifiedDiff(diff), true)
  assert.equal(looksLikeUnifiedDiff('--- a\n+++ b'), false)
  assert.equal(looksLikeUnifiedDiff('@@ -1 +1 @@\n+a'), false)
  assert.equal(looksLikeUnifiedDiff(''), false)
})
