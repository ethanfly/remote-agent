import { version } from '../package.json'

// Pin the offer to this bundle even if a newer server has taken over the API.
export function SourceLink() {
  return <a className="source-link" href={`https://github.com/ethanfly/remote-agent/tree/v${version}`}
    title={`Remote Agent v${version} 完整对应源码与构建脚本 · AGPL-3.0`} target="_blank" rel="noreferrer">源码</a>
}
