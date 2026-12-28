export type Report = { Status: string; Platform: string; Version: string; SHA256: string }
export const messages: Record<string, string> = {
  verify: '正在核验安装包', stage: '正在写入用户目录', recheck: '正在检查运行依赖和版本',
  installed: '已安装，版本复检通过', ready: '签名、架构和摘要通过',
  unconfigured: '待配置，请管理员检查本机公钥、签名清单及系统架构',
  integrity: '文件缺失、格式错误或摘要不符', occupied: '已有同版或更高版本，请在本机检查',
  busy: '该 Agent 正在处理，请稍后重试', changed: '安装包已变化，请重新预览',
  storage: '请检查目录权限和可用空间', dependency: '运行依赖缺失、启动超时或版本不符',
  denied: '操作已取消或授权失效', home: '无法定位用户目录', failed: '审批未通过、超时或设备断开',
}
export async function readInstall(stream: ReadableStream<Uint8Array>, log: (line: string) => void) {
  const reader = stream.getReader()
  const decoder = new TextDecoder()
  let pending = ''
  while (true) {
    const { value, done } = await reader.read()
    if (done) throw new Error('安装响应中断，请重新预览')
    const lines = (pending + decoder.decode(value, { stream: true })).split('\n')
    pending = lines.pop() || ''
    for (const line of lines) {
      const report: Report = JSON.parse(line)
      if (!Object.hasOwn(messages, report.Status)) throw new Error('未知安装状态')
      if (['verify', 'stage', 'recheck'].includes(report.Status)) log(messages[report.Status])
      else return report
    }
  }
}
