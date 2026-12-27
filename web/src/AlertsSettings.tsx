import { connectEvents } from './events'
import React, { useCallback, useEffect, useState } from 'react'
import { api } from './api'
import { IconAlert, IconDownload, IconRefresh, IconShield, IconUpload } from './Icons'
import { formatBytes } from './Attachments'
import type { AlertConfigView, AlertEvent, MaintenanceOverview } from './types'

const kindLabel: Record<string, string> = {
  offline: '设备离线',
  recovery: '恢复在线',
  update_failed: '更新失败',
  estop: '本机急停',
  test: '通道测试',
}

export function AlertsSettings({ flash }: { flash: (text: string, kind?: 'ok' | 'err' | 'info') => void }) {
  const [cfg, setCfg] = useState<AlertConfigView | null>(null)
  const [webhookSecret, setWebhookSecret] = useState('')
  const [smtpPassword, setSmtpPassword] = useState('')
  const [smtpToText, setSmtpToText] = useState('')
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState('')
  const [testResults, setTestResults] = useState<Record<string, string> | null>(null)

  const [events, setEvents] = useState<AlertEvent[]>([])
  const [overview, setOverview] = useState<MaintenanceOverview | null>(null)
  const [retentionDays, setRetentionDays] = useState('30')
  const [maintBusy, setMaintBusy] = useState('')
  const [maintMsg, setMaintMsg] = useState('')

  const loadAll = useCallback(async () => {
    try {
      const res = await api.getAlertConfig()
      setCfg(res.config)
      setSmtpToText((res.config.smtp.to || []).join(', '))
    } catch (err) {
      flash((err as Error).message, 'err')
    }
    api.listAlertEvents().then(setEvents).catch(() => {})
    api.getMaintenance().then((ov) => {
      setOverview(ov)
      setRetentionDays(String(ov.audit_retention_days))
    }).catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    void loadAll()
    const es = connectEvents('/api/v1/events')
    es.addEventListener('snapshot', () => void loadAll())
    es.addEventListener('alert_event', (e) => {
      try {
        const ev = JSON.parse((e as MessageEvent).data) as AlertEvent
        if (!ev || !ev.id) return
        setEvents((prev) => [ev, ...prev.filter((x) => x.id !== ev.id)].slice(0, 100))
      } catch {
        // ignore malformed event
      }
    })
    return () => es.close()
  }, [loadAll])

  const saveCfg = async () => {
    if (!cfg) return
    setSaving(true)
    try {
      const payload: Record<string, unknown> = {
        enabled: cfg.enabled,
        offline_after_sec: Number(cfg.offline_after_sec) || 120,
        notify_on_offline: cfg.notify_on_offline,
        notify_on_recovery: cfg.notify_on_recovery,
        notify_on_update_failed: cfg.notify_on_update_failed,
        notify_on_estop: cfg.notify_on_estop,
        webhook_url: cfg.webhook_url,
        webhook_type: cfg.webhook_type,
        webhook_secret: webhookSecret || '',
        smtp: {
          enabled: cfg.smtp.enabled,
          host: cfg.smtp.host,
          port: Number(cfg.smtp.port) || 465,
          username: cfg.smtp.username,
          password: smtpPassword || '',
          from: cfg.smtp.from,
          to: smtpToText.split(/[,，\n;]+/).map((s) => s.trim()).filter(Boolean),
          use_tls: cfg.smtp.use_tls,
        },
      }
      const res = await api.saveAlertConfig(payload)
      setCfg(res.config)
      setSmtpToText((res.config.smtp.to || []).join(', '))
      setWebhookSecret('')
      setSmtpPassword('')
      flash('告警配置已保存（密码与密钥已加密存储）', 'ok')
      api.listAlertEvents().then(setEvents).catch(() => {})
    } catch (err) {
      flash(`保存失败：${(err as Error).message}`, 'err')
    } finally {
      setSaving(false)
    }
  }

  const runTest = async (channel: 'webhook' | 'smtp' | 'all') => {
    setTesting(channel)
    setTestResults(null)
    try {
      // Save current non-secret fields first? No — test saved config to avoid surprises; remind user if unsaved.
      const res = await api.testAlert(channel)
      setTestResults(res.results)
      const vals = Object.values(res.results)
      const okCount = vals.filter((v) => v === 'ok').length
      flash(okCount ? `告警测试完成（${okCount} 个渠道成功）` : '告警测试已执行，请查看下方结果详情', okCount ? 'ok' : 'info')
      api.listAlertEvents().then(setEvents).catch(() => {})
    } catch (err) {
      flash(`测试请求失败：${(err as Error).message}`, 'err')
    } finally {
      setTesting('')
    }
  }

  const runBackup = async () => {
    setMaintBusy('backup')
    setMaintMsg('')
    try {
      const res = await api.runBackupNow()
      setOverview(res.overview)
      setMaintMsg(`备份完成：${res.file}`)
      flash('SQLite 在线备份与签名私钥归档完成', 'ok')
    } catch (err) {
      setMaintMsg(`备份失败：${(err as Error).message}`)
      flash((err as Error).message, 'err')
    } finally {
      setMaintBusy('')
    }
  }

  const runCleanup = async () => {
    const days = Number(retentionDays) || overview?.audit_retention_days || 30
    if (!window.confirm(`确定立即清理超过 ${days} 天的工具调用审计、已结束审批记录与过期孤儿附件？此操作不可撤销。`)) return
    setMaintBusy('cleanup')
    setMaintMsg('')
    try {
      const res = await api.cleanupAuditNow(days)
      setOverview(res.overview)
      setMaintMsg(`清理完成：删除工具审计 ${res.tool_calls_deleted} 条、审批记录 ${res.approvals_deleted} 条、孤儿附件 ${res.attachments_deleted} 个`)
      flash('审计清理已完成')
    } catch (err) {
      setMaintMsg(`清理失败：${(err as Error).message}`)
      flash((err as Error).message, 'err')
    } finally {
      setMaintBusy('')
    }
  }

  const saveRetention = async () => {
    const days = Number(retentionDays)
    setMaintBusy('retention')
    try {
      const ov = await api.saveMaintenance({ audit_retention_days: days })
      setOverview(ov)
      setRetentionDays(String(ov.audit_retention_days))
      flash(`审计保留天数已设为 ${ov.audit_retention_days} 天`)
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setMaintBusy('')
    }
  }

  return (
    <>
      <div className="card">
        <div className="row-between" style={{ marginBottom: 10 }}>
          <strong className="card-title"><IconAlert size={15} style={{ verticalAlign: -3, marginRight: 6 }} />异常告警通知（管理员）</strong>
          <span className={`pill ${cfg?.enabled ? 'pill-ok' : ''}`}>{cfg?.enabled ? '已开启' : '未开启'}</span>
        </div>
        <div className="muted" style={{ marginBottom: 12, fontSize: 12.5 }}>
          支持企业微信、钉钉、飞书、通用 Webhook 与 SMTP 邮件。断线先经过 15 秒宽限期，再按离线阈值判定；同类同设备告警 10 分钟内冷却防刷屏。
        </div>

        {!cfg ? (
          <div className="muted mono" style={{ padding: '16px 0' }}>正在加载告警配置…</div>
        ) : (
          <>
            <label className="toggle" style={{ borderTop: '1px solid var(--border)' }}>
              <span>启用异常告警总开关（关闭时不发送任何自动告警，下方「测试」不受影响）</span>
              <input type="checkbox" checked={cfg.enabled} onChange={(e) => setCfg({ ...cfg, enabled: e.target.checked })} />
            </label>

            <div className="field" style={{ marginTop: 10, maxWidth: 280 }}>
              <label>持续离线多少秒后触发告警（秒，≥15）</label>
              <input
                type="number"
                min={15}
                max={86400}
                className="input mono"
                value={cfg.offline_after_sec}
                onChange={(e) => setCfg({ ...cfg, offline_after_sec: Number(e.target.value) })}
              />
            </div>

            <div className="grid-2" style={{ gap: '0 20px', marginBottom: 10 }}>
              <label className="toggle" style={{ borderBottom: 'none' }}>
                <span>设备离线告警</span>
                <input type="checkbox" checked={cfg.notify_on_offline} onChange={(e) => setCfg({ ...cfg, notify_on_offline: e.target.checked })} />
              </label>
              <label className="toggle" style={{ borderBottom: 'none' }}>
                <span>离线恢复上线通知（此前触发过离线告警时）</span>
                <input type="checkbox" checked={cfg.notify_on_recovery} onChange={(e) => setCfg({ ...cfg, notify_on_recovery: e.target.checked })} />
              </label>
              <label className="toggle" style={{ borderBottom: 'none' }}>
                <span>执行端自动更新失败告警</span>
                <input type="checkbox" checked={cfg.notify_on_update_failed} onChange={(e) => setCfg({ ...cfg, notify_on_update_failed: e.target.checked })} />
              </label>
              <label className="toggle" style={{ borderBottom: 'none' }}>
                <span>设备本机急停（暂停）告警</span>
                <input type="checkbox" checked={cfg.notify_on_estop} onChange={(e) => setCfg({ ...cfg, notify_on_estop: e.target.checked })} />
              </label>
            </div>

            <div className="sub-card-head">Webhook 通知（企业微信 / 钉钉 / 飞书 / 通用 JSON）</div>
            <div className="grid-2" style={{ gap: 12, marginTop: 10 }}>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>机器人 / Webhook 类型</label>
                <select className="select" value={cfg.webhook_type} onChange={(e) => setCfg({ ...cfg, webhook_type: e.target.value })}>
                  <option value="generic">通用 JSON（type / title / body / severity…）</option>
                  <option value="wecom">企业微信群机器人（text）</option>
                  <option value="dingtalk">钉钉自定义机器人（text，支持加签）</option>
                  <option value="feishu">飞书自定义机器人（text，支持签名校验）</option>
                </select>
              </div>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>加签 Secret（可选，钉钉填 SEC 开头密钥，飞书填签名密钥）</label>
                <input
                  type="password"
                  className="input mono"
                  value={webhookSecret}
                  autoComplete="new-password"
                  placeholder={cfg.has_webhook_secret ? '已配置（留空保持不变，输入 - 清除）' : '可选：机器人安全设置中的签名密钥'}
                  onChange={(e) => setWebhookSecret(e.target.value)}
                />
              </div>
            </div>
            <div className="field" style={{ marginTop: 10 }}>
              <label>Webhook URL</label>
              <input className="input mono" value={cfg.webhook_url} onChange={(e) => setCfg({ ...cfg, webhook_url: e.target.value })} placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..." />
            </div>

            <div className="sub-card-head">SMTP 邮件通知</div>
            <label className="toggle" style={{ marginTop: 4 }}>
              <span>启用邮件发送（465 端口走 SSL/TLS，其他端口按勾选尝试 STARTTLS）</span>
              <input type="checkbox" checked={cfg.smtp.enabled} onChange={(e) => setCfg({ ...cfg, smtp: { ...cfg.smtp, enabled: e.target.checked } })} />
            </label>
            <div className="grid-2" style={{ gap: 12, marginTop: 10 }}>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>SMTP 服务器地址</label>
                <input className="input mono" value={cfg.smtp.host} onChange={(e) => setCfg({ ...cfg, smtp: { ...cfg.smtp, host: e.target.value } })} placeholder="smtp.qq.com / smtp.exmail.qq.com" />
              </div>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>端口</label>
                <input type="number" className="input mono" value={cfg.smtp.port} onChange={(e) => setCfg({ ...cfg, smtp: { ...cfg.smtp, port: Number(e.target.value) } })} placeholder="465" />
              </div>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>登录账号（用户名）</label>
                <input className="input mono" value={cfg.smtp.username} onChange={(e) => setCfg({ ...cfg, smtp: { ...cfg.smtp, username: e.target.value } })} placeholder="bot@example.com" />
              </div>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>密码 / 授权码 {cfg.smtp.has_password && <span className="pill pill-ok" style={{ fontSize: 10, marginLeft: 4 }}>已保存</span>}</label>
                <input
                  type="password"
                  className="input mono"
                  value={smtpPassword}
                  autoComplete="new-password"
                  placeholder={cfg.smtp.has_password ? '已配置（留空保持不变，输入 - 清除）' : '邮箱授权码'}
                  onChange={(e) => setSmtpPassword(e.target.value)}
                />
              </div>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>发件人地址（留空默认用登录账号）</label>
                <input className="input mono" value={cfg.smtp.from} onChange={(e) => setCfg({ ...cfg, smtp: { ...cfg.smtp, from: e.target.value } })} placeholder="bot@example.com" />
              </div>
              <div className="field" style={{ marginBottom: 0 }}>
                <label>收件人（多个用逗号分隔）</label>
                <input className="input mono" value={smtpToText} onChange={(e) => setSmtpToText(e.target.value)} placeholder="ops1@example.com, ops2@example.com" />
              </div>
            </div>
            <label className="toggle-inline" style={{ marginTop: 8 }}>
              <input type="checkbox" checked={cfg.smtp.use_tls} onChange={(e) => setCfg({ ...cfg, smtp: { ...cfg.smtp, use_tls: e.target.checked } })} />
              使用 SSL/TLS 加密连接（非 465 端口且服务器支持时走 STARTTLS）
            </label>

            <div className="row" style={{ gap: 8, flexWrap: 'wrap', marginTop: 14 }}>
              <button className="btn btn-primary btn-sm" onClick={() => void saveCfg()} disabled={saving || Boolean(testing)}>
                {saving ? '保存中…' : '保存告警配置'}
              </button>
              <button className="btn btn-sm" onClick={() => void runTest('webhook')} disabled={Boolean(testing) || saving} title="测试已保存的 Webhook 配置（如需测试新填的 URL，请先点保存）">
                {testing === 'webhook' ? '发送中…' : '测试 Webhook'}
              </button>
              <button className="btn btn-sm" onClick={() => void runTest('smtp')} disabled={Boolean(testing) || saving}>
                {testing === 'smtp' ? '发送中…' : '测试邮件'}
              </button>
              <button className="btn btn-sm btn-accent" onClick={() => void runTest('all')} disabled={Boolean(testing) || saving}>
                {testing === 'all' ? '发送中…' : '测试全部渠道'}
              </button>
            </div>
            <div className="muted" style={{ fontSize: 11.5, marginTop: 6 }}>提示：「测试」直接发送已保存的配置，修改参数后请先点击「保存告警配置」再测试。</div>

            {testResults && (
              <div className="test-result-box">
                {Object.entries(testResults).map(([ch, val]) => (
                  <div key={ch} className="row" style={{ gap: 8, padding: '3px 0' }}>
                    <span className="mono" style={{ fontWeight: 600, minWidth: 70 }}>{ch}</span>
                    <span className={`pill ${val === 'ok' ? 'pill-ok' : 'pill-medium'}`} style={{ whiteSpace: 'normal' }}>{val}</span>
                  </div>
                ))}
              </div>
            )}
          </>
        )}
      </div>

      <div className="card">
        <div className="row-between" style={{ marginBottom: 10 }}>
          <strong className="card-title">最近告警事件（实时）</strong>
          <button className="btn btn-sm btn-ghost" onClick={() => api.listAlertEvents().then(setEvents).catch(() => {})}>
            <IconRefresh size={12} /> 刷新
          </button>
        </div>
        {events.length ? (
          <div className="table-wrap" style={{ maxHeight: 340, overflowY: 'auto', border: '1px solid var(--border)', borderRadius: 'var(--r-sm)' }}>
            <table>
              <thead>
                <tr>
                  <th>时间</th>
                  <th>类型</th>
                  <th>设备 / 标题</th>
                  <th>各渠道发送结果</th>
                </tr>
              </thead>
              <tbody>
                {events.map((ev) => (
                  <tr key={ev.id}>
                    <td className="mono muted" style={{ whiteSpace: 'nowrap', fontSize: 11.5 }}>
                      {new Date(ev.created_at).toLocaleString('zh-CN', { hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' })}
                    </td>
                    <td>
                      <span className={`pill ${ev.kind === 'offline' ? 'pill-critical' : ev.kind === 'recovery' ? 'pill-ok' : ev.severity === 'warning' ? 'pill-medium' : ''}`}>
                        {kindLabel[ev.kind] || ev.kind}
                      </span>
                    </td>
                    <td>
                      <strong style={{ fontSize: 12 }}>{ev.title}</strong>
                      <div className="muted" style={{ fontSize: 11.5, marginTop: 2 }}>{ev.message}</div>
                    </td>
                    <td>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                        {Object.entries(ev.channel_results || {}).map(([ch, res]) => (
                          <span key={ch} className="mono" style={{ fontSize: 11, color: res === 'ok' ? 'var(--ok-text)' : res.startsWith('失败') ? 'var(--danger-text)' : 'var(--muted)' }}>
                            {ch}: {res}
                          </span>
                        ))}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="muted" style={{ padding: '14px 0', fontSize: 12.5 }}>暂无告警事件。点击上方「测试」按钮可生成一条测试记录。</div>
        )}
      </div>

      <div className="card">
        <div className="row-between" style={{ marginBottom: 10 }}>
          <strong className="card-title"><IconShield size={15} style={{ verticalAlign: -3, marginRight: 6 }} />数据备份与审计保留（管理员）</strong>
          <span className="pill mono">{overview?.dialect || '…'}</span>
        </div>
        <div className="muted" style={{ fontSize: 12.5, marginBottom: 12 }}>
          每日自动执行一次 SQLite 在线备份（<code>VACUUM INTO</code>，不影响服务读写）并归档更新签名私钥到私有目录（0700/0600，各保留最近 7 份）。
          {overview?.dialect && overview.dialect !== 'sqlite' && ' 当前为 PostgreSQL，VACUUM INTO 仅支持 SQLite，请使用数据库原生备份。'}
        </div>

        {overview && (
          <>
            <div className="kv-ledger">
              <div><span>数据库文件大小</span><strong className="mono">{overview.dialect === 'sqlite' ? formatBytes(overview.db_size_bytes) : '—'}</strong></div>
              <div><span>上次备份时间</span><strong className="mono">{overview.state.last_backup_at ? new Date(overview.state.last_backup_at).toLocaleString('zh-CN', { hour12: false }) : '从未备份'}</strong></div>
              <div><span>上次清理时间</span><strong className="mono">{overview.state.last_cleanup_at ? new Date(overview.state.last_cleanup_at).toLocaleString('zh-CN', { hour12: false }) : '—'}</strong></div>
            </div>

            {overview.state.last_backup_error && (
              <div className="preview-error" style={{ border: '1px solid var(--danger-border)', borderRadius: 'var(--r-sm)', marginBottom: 10 }}>
                上次备份失败：{overview.state.last_backup_error}
              </div>
            )}

            <div className="row" style={{ gap: 8, flexWrap: 'wrap', alignItems: 'center', marginBottom: 12 }}>
              <label className="row" style={{ gap: 6, fontSize: 12.5 }}>
                <span className="muted">审计保留天数</span>
                <input type="number" min={1} max={3650} className="input mono" style={{ width: 90, padding: '5px 8px' }} value={retentionDays} onChange={(e) => setRetentionDays(e.target.value)} />
              </label>
              <button className="btn btn-sm" onClick={() => void saveRetention()} disabled={Boolean(maintBusy)}>保存保留天数</button>
              <button className="btn btn-sm btn-primary" onClick={() => void runBackup()} disabled={Boolean(maintBusy)}>
                <IconUpload size={13} /> {maintBusy === 'backup' ? '备份中…' : '立即备份'}
              </button>
              <button className="btn btn-sm btn-danger" onClick={() => void runCleanup()} disabled={Boolean(maintBusy)}>
                <IconAlert size={13} /> {maintBusy === 'cleanup' ? '清理中…' : '立即清理审计'}
              </button>
            </div>

            {maintMsg && <div className="fm-inline-notice mono" style={{ marginBottom: 10, borderRadius: 'var(--r-sm)' }}>{maintMsg}</div>}

            <div className="sub-card-head">备份文件列表</div>
            <div className="table-wrap" style={{ marginTop: 8, border: '1px solid var(--border)', borderRadius: 'var(--r-sm)' }}>
              <table>
                <thead>
                  <tr>
                    <th>文件名</th>
                    <th>类型</th>
                    <th>大小</th>
                    <th>时间</th>
                    <th style={{ textAlign: 'right' }}>下载</th>
                  </tr>
                </thead>
                <tbody>
                  {(overview.backups || []).map((b) => (
                    <tr key={b.name}>
                      <td className="mono" style={{ fontSize: 12 }}>{b.name}</td>
                      <td><span className={`pill ${b.kind === 'db' ? 'pill-accent' : ''}`}>{b.kind === 'db' ? '数据库' : '签名密钥'}</span></td>
                      <td className="mono muted">{formatBytes(b.size)}</td>
                      <td className="mono muted" style={{ fontSize: 11.5 }}>{new Date(b.created_at).toLocaleString('zh-CN', { hour12: false })}</td>
                      <td style={{ textAlign: 'right' }}>
                        <a className="btn btn-sm btn-ghost" href={`/api/v1/system/backup/download/${encodeURIComponent(b.name)}`} download>
                          <IconDownload size={12} /> 下载
                        </a>
                      </td>
                    </tr>
                  ))}
                  {!(overview.backups || []).length && (
                    <tr><td colSpan={5} className="muted" style={{ textAlign: 'center', padding: 20 }}>暂无备份文件，点击「立即备份」创建第一份在线备份。</td></tr>
                  )}
                </tbody>
              </table>
            </div>
            <div className="muted" style={{ fontSize: 11.5, marginTop: 8 }}>
              安全提示：签名密钥文件（signing-*.key）同样可用上方链接下载到本地妥善保管；请妥善保护备份文件，勿泄露或提交到代码仓库。
            </div>
          </>
        )}
      </div>
    </>
  )
}
