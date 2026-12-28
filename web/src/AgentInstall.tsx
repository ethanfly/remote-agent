import { useEffect, useState } from 'react'
import { messages, readInstall, type Report } from './installStream'

const login: Record<string, string> = {
  pi: '启动 pi 后使用 /login 选择供应商', codex: '在本机运行 codex login 完成浏览器授权',
  claude: '启动 claude 后按提示登录 Anthropic', opencode: '运行 opencode auth login 选择供应商',
  antigravity: '启动 agy，按提示登录 Google 账号', valimart: '在公司客户端完成网关登录并检查 CLI 授权',
}
export function AgentInstall({ device, provider, installed }: { device: string; provider: string; installed: (version: string) => void }) {
  const [report, setReport] = useState<Report>()
  const [lines, setLines] = useState<string[]>([])
  const [active, setActive] = useState<AbortController>()
  useEffect(() => () => active?.abort(), [active])
  async function run(apply: boolean) {
    const controller = new AbortController()
    setActive(controller)
    setLines([apply ? '请在设备本机确认安装' : '等待审批或检查中'])
    setReport(undefined)
    const timeout = setTimeout(() => controller.abort(), 180000)
    try {
      const res = await fetch('/api/v1/devices/' + encodeURIComponent(device) + '/agents/install', {
        method: 'POST', credentials: 'include', signal: controller.signal, headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ Provider: provider, Apply: apply, Version: apply ? report?.Version : '', SHA256: apply ? report?.SHA256 : '' }),
      })
      if (!res.ok || !res.body) throw new Error()
      const result = await readInstall(res.body, line => setLines(previous => [...previous, line]))
      setLines(previous => previous.slice(1))
      setReport(result)
      if (result.Status === 'installed') installed(result.Version)
    } catch {
      setLines([controller.signal.aborted ? '已请求取消或超时，请重新检查结果' : '连接中断或授权失效，请重新检查'])
    } finally {
      clearTimeout(timeout)
      setActive(undefined)
    }
  }
  return <details style={{ overflowWrap: 'anywhere' }}>
    <summary style={{ paddingBlock: 10, cursor: 'pointer' }}>安装 / 升级</summary>
    <p>管理员签名离线包 · 独立 CLI · 用户目录并存，Agent 中心优先使用新版。需本机确认，Linux 需 Zenity。</p>
    <div role="status">{lines.map((line, i) => <div key={i}>{line}</div>)}
      {report && <><strong>{messages[report.Status]}</strong><div>{report.Platform} {report.Version}</div>
        {report.SHA256 && <small>SHA256 {report.SHA256}</small>}</>}
    </div>
    {active ? <button className="btn" onClick={() => active.abort()}>取消</button> : <>
      <button className="btn" onClick={() => run(false)}>{lines.length ? '重新检查' : '预览安装包'}</button>
      {report?.Status === 'ready' && <button className="btn" onClick={() => run(true)}>安装 {report.Version}</button>}
    </>}
    <p>{login[provider]}。请在本机操作，凭据留在设备上。</p>
  </details>
}
