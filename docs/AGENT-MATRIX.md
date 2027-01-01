# Agent 中心与个人微信验收矩阵

2026-12-28。Windows amd64 本地运行 Go 服务、SQLite、WebSocket 和设备执行端。下表的历史来自临时目录，CLI、ACP、安装包和微信均为测试夹具。Linux amd64 仅交叉编译，双方均未验证真实登录、真实发行物或桌面审批。

| Agent | 探测与历史夹具 | 新建 | 指定会话继续 | 管理 | 安装与升级 |
| --- | --- | --- | --- | --- | --- |
| Pi | pi，sessions JSONL | RPC prompt | --session 指定文件 | 本站标记 | 签名夹具，npm 多文件包不可用 |
| Codex | codex，含 archived_sessions | exec --json | exec resume 指定 UUID | 本站标记 | 签名夹具及 HTTP → WS 假包复检 |
| Claude Code | claude，projects JSONL | -p stream-json | --resume 指定 ID | 本站标记 | 签名夹具 |
| OpenCode | opencode，SQLite session/message/part | ACP session/new | list 后 load | 本站标记 | 签名夹具 |
| Antigravity CLI | agy，conversation_summaries.db 仅摘要，正文不可用 | ACP session/new | list 后 resume | 本站标记 | 签名夹具 |
| Valimart Harness | valimart，独立 opencode.db 和 opencode-local.db，session_v2 | ACP session/new | list 后 load | 本站标记 | 企业签名夹具，桌面启动器不可用 |

- TestProbeLayouts、TestHistory 验证目录、项目范围与内容过滤。本站标记包括别名、置顶、归档和恢复，HTTP 管理用 Pi 样例验证，六家共用逻辑。
- TestChat、TestACP 在临时 HOME 运行假进程，验证逐段输出、继续、停止和重开。实际 CLI 须安装并完成本机登录，ACP 需通过帮助、身份和会话能力检查。每轮需要设备和目录授权，开启 `require_local_high_risk` 时还需本机确认。工作台操作见 [Agent 中心](../README.md#agent-中心)。
- TestSignedInstall 验证六家签名清单。真实渠道均待管理员核验并预置独立 PE 或 ELF、签名和公钥。仅支持 Windows/Linux amd64 或 arm64，验证版本启动，缺失清单时禁用。操作见 [交付记录](DELIVERY.md)。
- 微信验收使用设置页对应的 HTTP 接口和模拟 iLink。手机浏览器扫码、真实消息投递、Linux 运行、ARM64、PostgreSQL 待验。
