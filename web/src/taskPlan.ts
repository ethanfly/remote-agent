export type Step = { Failed?: boolean; Optional: boolean; Supplement: boolean; Skipped: boolean; Started: number; Elapsed: number }

export function stepView(state: string, done: number, index: number, step: Step, now: number) {
  const active = ['running', 'pausing', 'cancelling'].includes(state) && index === done
  const editable = !step.Skipped && index >= done && !active && ['queued', 'paused', 'running', 'pausing'].includes(state)
  const elapsed = step.Elapsed + (active && step.Started ? Math.max(0, now - step.Started) : 0)
  let status = '待执行'
  if (step.Skipped) status = '已跳过'
  else if (step.Failed) status = '失败'
  else if (index < done) status = '完成'
  else if (active) status = '执行中'
  else if (state === 'cancelled') status = '已取消'
  else if (index === done && state === 'failed') status = '失败'
  else if (index === done && state === 'confirm') status = '待核查'
  return { editable, status, elapsed }
}
