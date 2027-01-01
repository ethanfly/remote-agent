import { agents } from './agentWorkspace'

// Local monograms share one shape across the rail, tabs and messages.
const marks: Record<string, string> = { pi: 'π', claude: 'Cl', codex: 'Cx', opencode: 'Oc', antigravity: 'Ag', valimart: 'V' }
export function AgentMark({ provider }: { provider: string }) {
  return <span className="agent-mark" data-provider={provider} title={agents[provider]} aria-hidden="true">{marks[provider]}</span>
}
