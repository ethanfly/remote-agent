import type { Device } from './types'

export function inventoryState(device: Device) {
  const enabled = device.owner_id && device.policy?.agent_center_owner === device.owner_id
  const reason = !enabled ? '请在「策略与共享」启用 Agent 中心并保存'
    : device.status !== 'online' ? '设备离线，重新连接后可刷新'
    : device.paused ? '设备已暂停'
    : !device.capabilities?.includes('agents.probe') ? '执行端不支持，请更新后重连' : ''
  return { reason, key: JSON.stringify([device.id, device.owner_id, reason, device.version, device.allowed_roots, device.capabilities]) }
}
