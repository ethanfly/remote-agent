import type { Device } from './types'

export function inventoryState(device: Device) {
  const enabled = device.owner_id && device.policy?.agent_center_owner === device.owner_id
  const reason = !enabled ? '启用后，可查看本机 Agent 安装状态、历史对话，并通过兼容的 CLI 发送消息。仅设备本人可使用。'
    : device.status !== 'online' ? '设备离线，重新连接后可刷新'
    : device.paused ? '设备已暂停'
    : !device.capabilities?.includes('agents.probe') ? '执行端不支持，请更新后重连' : ''
  return { enabled, reason, key: JSON.stringify([device.id, device.owner_id, reason, device.version, device.allowed_roots, device.capabilities]) }
}
