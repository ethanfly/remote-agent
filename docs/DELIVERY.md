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

## 1.5b 请求指标与故障恢复 · 2026-12-28

本单元已实现并完成本地专项验证。服务启动时 internal/store/store.go 为 messages 增加 trace_json 文本列，旧记录默认空串，旧客户端可忽略 trace。版本随 1.5 里程碑更新。

| 能力 | 实现路径 | 验收步骤及本地结果 |
| --- | --- | --- |
| 请求 ID 与耗时 | internal/server/agent/recovery.go、runner.go、stream.go，web/src/App.tsx | 展开助手消息的请求详情，查看每步准备（含上步工具）、首字、总耗时及各次尝试的模型、状态、耗时和 ID。兼容协议回退共用尝试 ID。TestRecovery 验证 X-Request-ID，TestAttachmentUploadAndMultimodalTurn 验证停止后重读首字指标。通过 |
| 用量及缓存 | stream.go、web/src/stream.ts、types.ts | 流式请求 include_usage，兼容 JSON 和流末尾 usage。查看输入、输出、总 Token 和缓存命中数。TestRecovery 检查末帧，web/stream.test.mjs 检查未知、零值和另一种缓存字段。通过 |
| 退避与健康探测 | recovery.go | 对临时错误且无文字及工具片段的请求按 250、500 ms 退避，每模型最多三次逻辑尝试。连续三次失败熔断 60 秒，下一次真实请求单飞探测。按用户、配置、地址及模型隔离，状态保存在进程内。TestRecovery 使用本地 503、模拟探测时间和取消上下文验证上限、探测互斥和退避中止。通过 |
| 单次备用授权 | internal/server/api/server.go、recovery.go、web/src/api.ts、App.tsx | 选择备用模型，核对接收地址及数据范围后确认发送。服务端核对 authorized_backup 的配置 ID、地址和模型并固定当轮配置。TestRecovery 验证无备用时失败及配置备用后熔断转发，附件集成测试验证无效授权返回 400。通过 |
| 手动断点继续 | server.go、runner.go、App.tsx | 停止生成后重新打开会话，选择模型点击继续。resume_from 仅接受当前用户最新可续断点，沿用会话执行锁，复用历史文本和工具结果，跳过附件推送、记忆读写与工具执行。附件集成测试验证跨用户 403、旧断点 409、上游强行返回工具时拦截、再续写仅增加文字回复。通过 |

### 复验与遗留

- Windows 本地沿用 1.5a 测试环境。go test ./internal/server/agent ./internal/server/api -run "Test(Recovery|StreamFragments|Model|AttachmentUpload|AgentExtensions)" -count=2 通过。
- node --test web/stream.test.mjs 两项通过，npm.cmd --prefix web run build、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出码 0，仍有用户目录模块版本缓存写入被拒绝提示。
- go test ./... 两次均在 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 的 Windows BitBlt 截屏失败，后者 HTTP 502。待交互桌面复验。
- 未验证真实供应商、手机浏览器确认流程、PostgreSQL、Linux 实机及多服务实例并发。续写限已保存的失败消息，仅生成文字。进程崩溃期间的任务恢复归入 1.6a。

## 1.5c 上下文、依赖与工具并发 · 2026-12-28

本单元实现及本地专项验证完成。复用 messages.trace_json 和原有工具记录，免迁移。版本元数据随 1.5 里程碑更新。

| 能力 | 实现路径 | 验收步骤和本地证据 |
| --- | --- | --- |
| 模型预算与计量 | internal/server/agent/context.go、runner.go、recovery.go，web/src/App.tsx、types.ts | 服务进程可配置 AGENT_CONTEXT_WINDOWS='{"small":9000}'，键为模型名称。默认窗口 32768，预留模型 MaxTokens 或默认 4096，取本轮主备较小输入额度。查看每步输入估计和预算。TestContextPacking 验证备用模型限额及超限拒绝，通过。 |
| 历史压缩 | context.go | 长对话优先保留当前指令与近期完整组，空间允许时附本地摘录摘要。TestContextPacking 验证中文长历史与最新指令，通过。 |
| 工具结果与原件 | context.go、runner.go，App.tsx 工具卡片 | 展开工具卡片或复制输出。模型副本按预算裁剪至最多 12000 字节正文，重复内容引用已保留的调用 ID。TestContextPacking 检查原件未改、重复引用、缺失结果时丢弃不完整组，通过。 |
| /context | runner.go、App.tsx | 输入框单独发送命令，查看历史文本与工具用量估计及模型预算。TestAgentExtensionsAndOpenVikingIntegration 两种协议均验证本地响应落库，通过。 |
| /compact | context.go、runner.go、internal/store/store.go | 无附件发送命令后查看摘要。TestContextReplay 重建两次，检查摘要及后续消息。集成测试核对命令落库，通过。 |
| /clear | 同上 | 单独发送后再次提问。集成测试核对新请求只含系统提示与新问题，通过。清空仅作用于会话模型上下文，历史记录和独立记忆服务仍可用。 |
| 记忆并行与降级 | runner.go、context.go | 召回与 Skills、附件及 MCP 准备并行。集成测试让本地 OpenViking 暂停返回，验证 1.5 秒超时后在 1.4 至 3 秒内继续回答并显示降级，通过。 |
| 记忆熔断 | context.go | TestContextIsolation 模拟连续三次失败、59 秒拒绝、60 秒恢复及其他作用域可用，通过。取消不计入失败。 |
| MCP 缓存 | runner.go | 按用户、设备、服务和配置隔离。五分钟后重新发现，失败跳过该服务。TestContextIsolation 验证 TTL 常量及指定服务跨作用域失效，集成测试验证本地 MCP 调用，通过。未实等五分钟。 |
| Skills 与依赖提示 | runner.go、App.tsx | 修改启用 Skill 后发起下一轮，查看回复下方记忆、MCP 和 Skills 状态。TestContextIsolation 在 SQLite 验证同用户命中、跨用户隔离、修改后刷新，通过。 |
| 只读并发与串行执行 | context.go、runner.go | 同一模型返回的连续 fs_read、fs_list、search_glob、search_grep 每批最多四项。写入、Shell、MCP 等逐个执行，沿用原审批和审计。TestContextBatch 同步验证并发峰值 4、写入前后隔离及返回顺序，通过。 |

### 验证范围及遗留

- Windows 工作树内使用 Go 构建缓存和临时目录，GOPROXY=off。go test ./internal/server/agent ./internal/server/api -run "Test(Context|AgentExtensions|AttachmentUpload)" -count=2 通过。
- npm.cmd --prefix web run build、node --test web/stream.test.mjs（2 项）、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出码 0，用户目录 Go 模块版本缓存写入仍提示拒绝访问。
- go test ./... 全量失败。TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 在 Windows BitBlt 截屏失败，后者 HTTP 502，待交互桌面复验。
- Token 按序列化字节数约每三字节一个、图片每张 1536 估算，实际用量见供应商返回值。摘要为有长度上限的本地摘录。缓存与熔断为进程内状态。未验证真实供应商、真实设备并发、手机浏览器、外部记忆及 MCP 服务、PostgreSQL、Linux 实机或多实例。
