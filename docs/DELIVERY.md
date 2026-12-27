# Remote Agent 交付记录

## 1.5a 模型流式响应与整轮停止 · 2026-12-28

本单元代码和本地专项验证完成。沿用现有消息表和最终 message 事件，SQLite 和 PostgreSQL 均无需迁移。版本元数据随 1.5 里程碑统一更新。

| 能力 | 实现路径 | 本地验收步骤及结果 |
| --- | --- | --- |
| 真流式增量 | internal/server/agent/stream.go、runner.go，web/src/App.tsx、stream.ts | 模型发送一个文本事件并保持连接，TestAttachmentUploadAndMultimodalTurn 在上游结束前收到 assistant_delta。前端按消息 ID 拼接并用终稿覆盖，web/stream.test.mjs 验证重复终稿去重。通过 |
| 分片工具参数 | stream.go、runner.go | TestStreamFragments 交错发送两个索引及拆分的函数名、参数，检查顺序和完整 JSON，拒绝截断、无效参数及长度中止。TestAgentExtensionsAndOpenVikingIntegration 的 stream 子测试验证 MCP 仅执行一次。通过 |
| 非流兼容 | stream.go | TestModelFallback 让本地服务明确拒绝 stream 后返回 JSON。上述 MCP 集成 json 子测试覆盖直接返回 JSON。通过 |
| 半途失败 | runner.go、stream.go | TestStreamFragments 模拟中途 EOF，TestModelTimeouts 在首片后暂停，均保留已读文本。附件集成测试停止后重新 GET 会话，部分答案只出现一次且含停止提示。通过 |
| 分阶段计时 | internal/server/config/config.go、.env.example、stream.go | TestModelTimeouts 分别模拟拨号阻塞、仅返回响应头、首片后停顿和总时限耗尽，核对中文阶段。通过 |
| 错误分类 | stream.go、runner.go | TestModelFallback 检查 429 优先于视觉提示及明确图片不支持响应。仅首步含图、无已生成文本且视觉不兼容时移除图片重试。通过 |
| 整轮停止 | internal/server/api/server.go、internal/server/agent/runner.go、stream.go，web/src/api.ts、App.tsx | 在聊天输入栏点「停止」，POST /api/v1/sessions/{id}/stop 经会话和操作权限检查后取消当前上下文，传递至模型、审批、设备工具及 MCP。TestAttachmentUploadAndMultimodalTurn 验证其他用户 403、同会话并发 409、模型连接取消、重复停止及历史恢复。通过 |

### 配置和复验

在服务端设置正整数秒并重启服务。LLM_CONNECT_TIMEOUT_SECONDS 默认 10（含 TLS），LLM_FIRST_TIMEOUT_SECONDS 默认 180（连接后等待首个响应数据），LLM_IDLE_TIMEOUT_SECONDS 默认 90（流片段间隔），LLM_TOTAL_TIMEOUT_SECONDS 默认 600（单次模型调用含非流回退）。旧配置自动使用默认值。调用期间会话详情返回 turn_active，旧客户端可继续读取完整消息。

Windows 本地使用工作树 bin 下的 Go 构建缓存和临时目录，关闭模块下载。测试进程从 PATH 排除不可执行的 WindowsApps 别名，使用系统 PowerShell。

- `go test ./internal/server/agent ./internal/server/api -run "Test(StreamFragments|Model|AttachmentUpload|AgentExtensions)" -count=2` 两轮通过。使用本地 httptest 和内存 SQLite。
- `node --test web/stream.test.mjs`、`npm.cmd --prefix web run build`、`go vet ./...`、`git diff --check` 通过。
- Linux amd64、CGO_ENABLED=0 的 `go build ./...` 退出码 0。Go 提示用户目录模块版本缓存写入被拒绝。
- `go test ./...` 全量未通过。最终运行 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 均在 Windows BitBlt 截屏失败，后者返回 HTTP 502。此前告警测试 TestAlertSendTestCooldownAndStatusTracking 曾出现事件 ID 冲突，复跑通过。

### 遗留环境

待在可交互 Windows 桌面复跑截图及后续端到端步骤。真实模型、反向代理、手机浏览器、设备审批中停止、PostgreSQL 和 Linux 实机运行未验证。真实断网期间的增量重放和拥塞恢复归入 1.5d。
