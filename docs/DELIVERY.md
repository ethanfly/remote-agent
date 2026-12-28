# Remote Agent 交付记录

## final-review · 2026-12-28 · 待验收

本次连续三轮（fr29、fr30、fr31）主屏及 HTTP 截屏均失败。第三轮独立复验见 bin/fr31control.log，命令如下。桌面名称校验、GDI 内存复制、预览审计、撤销断连通过。桌面 1×1、主屏及 HTTP 截屏均报 BitBlt Win32 6，HTTP 返回 502。沙箱外对照审批请求未成功，缺少授权 Windows 交互桌面上的同命令结果。若对照通过，再在该环境运行完整 go test ./...。若仍失败，保留日志进一步检查桌面源处理。

最新 1.7d 复验（bin/fr30pixel.log、fr30go.log）。新增 TestDesktopGDIOnePixel，检查交互桌面后直接用 GetDC(0) 和生产 copyGDIRegion 复制原点 1×1，不保存像素。桌面校验和内存位图通过，桌面单像素、主屏、HTTP 截屏均在 BitBlt 返回 Win32 6，HTTP 502。go test -count=1 -v ./... 退出 1，三处失败含新增对照。无需显示器枚举、DPI 覆盖、整屏分配和 JPEG 编码即可复现，根因未定。PreviewAndAudit、RevokeDisconnect 通过。在授权 Windows 交互桌面复跑下方命令时加入 TestDesktopGDIOnePixel。

web/src/ScreenControlModal.tsx、screenStream.ts 在 Win32 6 截屏错误、403、审批及桌面限制时暂停自动刷新和前台恢复，允许手动重试或重新开启自动刷新。手验时打开自动刷新，触发上述失败，切后台再返回，检查无自动请求，手动重试应发起一次。手机实测待验。web/screenStream.test.mjs 覆盖分类、取消待恢复请求、暂停和显式恢复。node --test web/*.test.mjs 34/34、npm.cmd --prefix web run build、go vet ./... 和 git diff --check 通过（bin/fr30node.log、fr30web.log、fr30vet.log）。Linux 构建沿用上一轮，本次 Go 仅新增 Windows 测试。

本轮 Windows amd64 复核，沿用下方逐项验收表。internal/agent/executor/desktop_windows.go 改为一次读取桌面名，查询失败、长度异常、缺终止符、空名和非 Default 均拒绝。screen_windows.go 将桌面检查与 GDI 操作固定在同一系统线程。TestValidateInputDesktop 覆盖上述拒绝路径与大小写兼容。未改变截屏成功断言。

go test -count=1 -v ./... 退出 1（bin/fr29go.log）。TestValidateInputDesktop、TestCopyGDIRegionMemory、PreviewAndAudit、RevokeDisconnect 通过。TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon/ScreenCapture 仍在 BitBlt 失败，Win32 6，后者 HTTP 502。沙箱外主屏对照审批请求失败，未执行。无法确认根因，仍需下列授权桌面对照。

| 范围 | 本轮通过的本地证据 |
|---|---|
| 1.5a–e | TestStreamFragments、TestModelFallback、TestContextIsolation、TestReplay。1.5e 沿用原基准，未重测内网性能 |
| 1.6a–d | App → TaskCenter、项目入口源码复核，ProjectHTTP 通过。任务、计划和通知专项沿用下文记录，未外发 |
| 1.7a–d | App 挂载终端、文件、Git、屏幕组件。TestTerminalWebSocket、TestProjectJournal、TestProjectGit 通过，截屏遗留见上 |
| 微信与六 Agent | App → WeixinSettings、AgentCenter，GET/POST /weixin。TestWeixinPairLimits、TestAgentCenter/NativeWeixin、TestChat、三家 TestACP、六家 TestHistory 与 TestSignedInstall 通过。AGENT-MATRIX.md 的夹具与不可用边界不变，Antigravity 仅摘要 |
| 1.8a–c | TaskCenter → Schedules、ModelMonitor。ScheduleHTTP、TestScheduleRestart、TestServiceConcurrentRecovery、TestMonitorRetriesAndMissingUsage、TestSQLite14BackupUpgradeRollback 通过 |

cmd/server、cmd/agentd、Makefile、Web 包与锁文件、App 版本占位均为 1.8.0。node --test web/*.test.mjs 33/33、npm.cmd --prefix web run build、go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./... 均退出 0（bin/fr29node.log、fr29web.log、fr29vet.log、fr29linux.log）。Web 分块体积提示及用户目录 Go 模块版本缓存拒写仍存在。git diff --check 通过。真实手机、Linux 运行、PostgreSQL、微信、模型、通知及厂商安装和登录均未验证。

连续三轮截屏复验（bin/audit287.log、bin/audit2811.log、bin/audit2812.log）均未通过。最后一次 -count=1 对照中 TestCopyGDIRegionMemory、PreviewAndAudit 和 RevokeDisconnect 通过，TestScreenCapturePrimary 与 TestEndToEndControlPlaneAndDaemon/ScreenCapture 仍报 BitBlt Win32 6（HTTP 502）。当前证据不能区分桌面环境和桌面源处理问题。下一步在已授权且具备正常 GDI 桌面截屏能力的 Windows 交互会话内执行以下命令，再执行 go test ./...。保持原成功断言。

~~~powershell
go test -count=1 -v ./internal/agent/executor ./internal/server/api -run '^(TestValidateInputDesktop|TestDesktopGDIOnePixel|TestScreenCapturePrimary|TestCopyGDIRegionMemory|TestEndToEndControlPlaneAndDaemon|TestScreenCaptureDedupAndPolicyGates)$'
~~~

1.7d 前端追加复验。web/src/ScreenControlModal.tsx 与 screenStream.ts 在后台取消请求尚未结束时合并前台恢复请求，等原请求退出后刷新一次，再次隐藏或关闭则清除待执行刷新。滚轮与点击共用坐标映射，避免右下边缘落到相邻显示器。手验时关闭自动刷新，在首帧加载时快速切到后台再返回，确认恢复一次，关闭后不再刷新。在负坐标副屏缩放后核对右下角滚轮与点击。实际手机及多屏交互待验。

web/screenStream.test.mjs 新增恢复、重复触发、取消、负坐标和零宽度用例。node --test web/*.test.mjs 33/33 通过（bin/audit289.log），npm.cmd --prefix web run build 通过（bin/audit2810.log），git diff --check 通过。Go 截屏专项 -count=1（bin/audit2811.log）内存位图、PreviewAndAudit、RevokeDisconnect 通过，真实桌面两项仍为 BitBlt Win32 6。下文 31/31 为新增用例前的结果。

最终复跑 go test -v ./... 退出 1（bin/audit287.log）。仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon/ScreenCapture 仍失败，均为 BitBlt Win32 6。两项新增测试及 RevokeDisconnect 通过。go vet ./...（bin/audit288.log）和 git diff --check 退出 0。需在授权交互桌面复验，根因未确认。

本轮复核（bin/audit280.log 为 go test -v -count=1 ./...，以下编号对应本节逐项表）。

- 1.5a–e 与 1.6a–d。TestStreamFragments、TestModelFallback、TestContextIsolation、TestReplay、ProjectHTTP 通过。复核 App 挂载的 TaskCenter 和项目入口。前端 node --test web/*.test.mjs 31/31 通过（audit283.log）。性能沿用此前回环数据，本轮无手机内网新样本。
- 1.7a–d。TestTerminalWebSocket、TestTerminalEmergencyStop、TestProjectJournal、TestProjectGit、PreviewAndAudit、RevokeDisconnect 通过。真实截屏两项失败，设备端和 HTTP 502 均报 BitBlt Win32 6。复核 App 中 TerminalPanel、ProjectFiles、ProjectGit、ScreenControlModal 入口。
- 1.7 扩展与 wx-core、wx-chat、channels-review。核对 App 所有者 AgentCenter、WeixinSettings、服务端 weixin 路由及矩阵。TestHistory 和 TestSignedInstall 各六家、TestChat、TestACP 三家、TestWeixinPairLimits 和 TestAgentCenter/NativeWeixin 通过。均为本地夹具，矩阵中不可用项不变。
- 1.8a–c。TaskCenter 挂载 Schedules 与 ModelMonitor。ScheduleHTTP、TestScheduleRestart、TestServiceConcurrentRecovery、TestSQLite14BackupUpgradeRollback 通过。cmd/server、cmd/agentd、Makefile、构建与发布脚本、Web 包与锁文件及 App 占位均为 1.8.0。npm.cmd --prefix web run build 成功，有分块体积警告（audit284.log）。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存拒写（audit282.log）。

1.7d 补修 internal/agent/executor/screen_windows.go。BitBlt 后先恢复内存 DC 先前的位图，再调用 GetDIBits，拒绝不完整行并在释放位图前销毁 DC。Windows 执行 go test ./internal/agent/executor -run 'TestCopyGDIRegionMemory|TestDIBRows' -v 通过。前者在真实 GDI 内存位图写入红蓝两点，调用生产路径验证偏移裁剪、上下行顺序、RGBA。后者覆盖零行错误传递、行数不符和完整读取。内存源通过不能证明桌面源可用，未改变桌面授权或原测试断言。

Windows 截屏复验。internal/agent/executor/screen_windows.go 检查 SelectObject 的返回值并保留 GDI 调用返回的非零 Win32 错误码。TestCaptureGDIError 覆盖非零、零和缺失错误码。bin/gdireview0.log 的全量测试中，TestScreenCapturePrimary 与 TestEndToEndControlPlaneAndDaemon/ScreenCapture 均在 BitBlt 返回 Win32 6（句柄无效），后者 HTTP 502。未证实锁屏或具体根因。仅排除这两项复跑及 go vet ./... 分别见 bin/gdireview1.log、bin/gdireview2.log，退出 0。需在可正常执行 GDI 截屏的授权 Windows 桌面复验这两项，保留原成功断言。

备份修改后复跑，bin/backupreview0.log 的 go test -v ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon/ScreenCapture 失败。bin/backupreview1.log 仅排除这两个用例后退出 0。两次 TestV14FeaturesEndToEnd 和 TestSQLite14BackupUpgradeRollback 均通过。bin/backupreview2.log、bin/backupreview3.log 分别对应 go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./...，退出 0。

1.8c SQLite 回退演练。核对 eb14d8d:migrations/sqlite.sql 和当前工作树的 Git 对象均为 aa87f391be2613b31c5eee54bc292a6d59128224。internal/store/upgrade18_test.go 新增 TestSQLite14BackupUpgradeRollback，在临时目录用该基础结构写入两个测试用户、设备、viewer 授权、会话和消息。调用 BackupSQLite 后以当前 Open 升级，写入价格，再将旧快照复制到独立路径，检查 integrity_check、旧消息和新增表缺失，重新升级核对所有者、授权、会话、消息以及新增价格未被带回。与 TestUpgrade18SQLite 一起 -count=1 通过。仅覆盖测试数据，未运行旧程序或使用生产库。

internal/store/ops_ext.go 改为独占创建目标，避免 VACUUM INTO 前删除旧快照。测试验证同名目标返回已存在错误且原文件逐字节不变，预先取消的请求不留下空文件。internal/server/maintenance/maintenance.go 的新备份文件名增加九位小数秒，数据库和配套文件共用时间戳，下载仍按原前后缀匹配。发生同名冲突时保留原件，需重新发起备份。

1.7d 追加复验。internal/server/api/screen_api.go 将原图和缩略图的十分钟私有缓存改为 private, no-store，预览元数据同样禁止存储。此变更适用于新响应，不清除已有客户端缓存。screen_v14_test.go 的 TestScreenCaptureDedupAndPolicyGates/PreviewAndAudit 使用固定像素，经设备执行端、WS、SQLite 和 HTTP 验证原图 320×200、原图与缩略图及无基帧增量请求均可解码为 JPEG、四类响应缓存头、单条成功审计不含 data_base64。父测试确认开启仅所有者可见后，普通操作员读取上述四类旧链接均为 403。未验证真实桌面像素或手机浏览器行为。

最新 bin/screenreview0.log 全量仅两项真实 BitBlt 检查失败。bin/screenreview1.log 仅排除这两项后通过，两个日志均有 PreviewAndAudit 通过记录。bin/screenreview2.log、bin/screenreview3.log 对应 go vet ./... 和 Linux amd64 交叉编译，均退出 0，模块版本缓存仍有拒写警告。

Windows 本地 GOPROXY=off，初次临时目录和默认构建缓存访问失败，改用工作树 bin/finaltemp、bin/finalcache。go test ./... 失败两项，TestScreenCapturePrimary 报 BitBlt 失败，TestEndToEndControlPlaneAndDaemon 在截屏处返回 502，需交互式桌面复测。初次复跑排除了整个设备端到端测试，以下为缩小排除范围后的复验结果。ScheduleHTTP 单独 -count=1 通过。go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./...、node --test web/*.test.mjs（31/31）、npm.cmd --prefix web run build、git diff --check 通过。Linux 构建有用户目录模块版本缓存拒写警告，前端有分块体积提示。日志依次见 bin/check00.log、check01.log、checkmonitor.log、check02.log、check10.log、review3.log、final3.log（本地忽略文件）。

设备回归复验（internal/server/api/e2e_test.go）将真实截屏与设备撤销断连独立为子测试，保留全部断言。go test -v ./... 仍因 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon/ScreenCapture 失败，见 bin/finalall.log。截屏失败后继续执行，RevokeDisconnect、NativeWeixin、ScheduleHTTP、ProjectHTTP 均通过。仅排除两个截屏用例的 go test -v -skip '^TestScreenCapturePrimary$|^TestEndToEndControlPlaneAndDaemon$/^ScreenCapture$' ./... 通过（bin/finalrest.log），覆盖本地模拟更新、权限审批、审计、模型管理和撤销断连。go vet ./... 复跑通过（bin/finalvet.log）。真实截图尺寸、JPEG 下载及截图审计仍待验。

本表补充下文同编号的实现路径、操作和专项证据。入口与路由采用源码核对，自动测试使用本机夹具。未操作真实手机或生产服务。服务端、agentd、Makefile、构建和发布脚本、Web 包与锁文件、App 版本占位均核对为 1.8.0。升级和回退沿用 1.8c 的备份及恢复步骤。

| 编号 | 核对入口及证据 | 遗留 |
|---|---|---|
| 1.5a | 会话流式响应和停止，server/agent 测试 | 真实模型断流 |
| 1.5b | 请求指标、重试与备用授权，模拟供应商 | 真实限流和网络超时 |
| 1.5c | 上下文压缩、依赖降级、工具调度，Go 测试 | 真实 MCP 和记忆服务 |
| 1.5d | 会话 events 路由、stream.test.mjs 重放合并 | 手机休眠后恢复 |
| 1.5e | performance.test.mjs，P95 对照沿用 1.5-review 回环样本 | 未重新采集内网首屏和弱网数据 |
| 1.6a | App → TaskCenter → tasks，任务持久化测试 | 真机锁屏 |
| 1.6b | 项目会话、ProjectHTTP | 真实多设备项目环境 |
| 1.6c | taskPlan.test.mjs，计划调整和步骤状态 | 长任务人工交互 |
| 1.6d | notifications 路由和 notifications.test.mjs | 未发真实通知 |
| 1.7a | TerminalPanel → terminal，terminalWire.test.mjs | Linux 实机和手机接管 |
| 1.7b | ProjectHTTP、TestProjectJournal、projectHistory.test.mjs | 手机编辑与冲突交互 |
| 1.7c | ProjectGit、TestProjectGit、gitActions.test.mjs | 仅临时仓库 |
| 1.7d | ScreenControlModal → screen-capture，screenStream.test.mjs | Windows 真实桌面截屏阻塞，移动触控待验 |
| 1.7agents / agents-index | 所有者 AgentCenter → probe，TestAgentCenter | 真实安装探测未验 |
| 1.7history | history 接口，TestHistory | Antigravity 样例仅摘要，无正文 |
| 1.7chat / agents-chat | chat 接口，TestChat、nativeSession.test.mjs | Pi、Codex、Claude 仅假 CLI |
| 1.7connect / agents-more | TestACP，按指定 ID 继续 | OpenCode、agy、Valimart 仅协议夹具 |
| 1.7install / agents-install | install 路由，TestSignedInstall、install.test.mjs | 六家真实签名清单待配置，Pi 多文件包不可用 |
| 1.7accept | 逐行核对 [六家矩阵](AGENT-MATRIX.md) | Linux 仅编译，未验证真实发行物 |
| wx-core | weixin GET/POST、server/weixin HTTP 模拟 | 无真扫码和投递 |
| wx-chat | WeixinSettings、TestWeixinPairLimits | 手机配对未验 |
| channels-review | TestAgentCenter/NativeWeixin 模拟原生会话链路 | 无真实微信到设备联调 |
| 1.8a | TaskCenter → Schedules → schedules，ScheduleHTTP | 多设备跨时区运行待验 |
| 1.8b | TestServiceConcurrentRecovery、TestServiceSignals | PostgreSQL 并发锁和实际通知待验 |
| 1.8c | ModelMonitor → monitor，ScheduleHTTP 新增重复 from、重复 to、无效百分号编码的 HTTP 400 断言。服务端拒绝歧义日期，读写共用校验。SQLite 基线结构回退演练见本节 | 生产数据、旧程序启动与 PostgreSQL 回退未验 |

## 1.8-review · 2026-12-28

以下复核沿用下文各项操作步骤和限制。任务中心 TaskCenter.tsx 已挂载 Schedules 与 ModelMonitor，server.go 注册两个登录态 GET/POST 路由，cmd/server/main.go 启动 RunSchedules。专项日志 bin/r18target.log，含本地 SQLite、HTTP、WS 和模拟模型的 TestV14FeaturesEndToEnd/ScheduleHTTP。

| 项目 | 本轮修复与复验 | 结果 |
|---|---|---|
| 1.8a | 生成草案后确认、停启、查看运行历史。api/schedules.go 使用当地年月日做独立日历运算，避免跨越缺失的午夜时多退一天。计划响应禁止缓存 | TestScheduleCalendar 含圣保罗 2018-11-05 00:30 回看前一天，TestScheduleRestart、TestScheduleDependencies、ScheduleHTTP 通过 |
| 1.8b | 异常后让两条健康样本并发完成，核对仅一次恢复事件。store/tasks.go 在任务事务内先确保监控行存在，PostgreSQL 加行锁后读取前态，旧样本不覆盖新状态 | TestServiceConcurrentRecovery、TestServiceRecovery、TestServiceSignals 通过，覆盖 SQLite 并发、重启、报告隔离、取消及非法信号。未真实发送通知，PostgreSQL 锁行为待实测 |
| 1.8c | 刷新监控并核对末次实际请求超时、备用模型熔断时的阶段均值。api/monitor.go 跳过末尾空记录和熔断项后归属耗时 | TestMonitorTrailingBreaker、TestMonitorRetriesAndMissingUsage、ScheduleHTTP 通过。internal/store/upgrade18_test.go 的 TestUpgrade18SQLite 以旧任务表夹具升级并重开，旧任务及新增计划、价格均保留。未使用完整旧库或实测备份回退 |

核对服务端、agentd、Makefile、构建和发布脚本、Web 包与锁文件、App 版本提示均为 1.8.0。升级回退步骤见下文。未发布或部署。手机浏览器、跨网多设备、真实模型和通知渠道、Linux 实机、PostgreSQL 与生产数据迁移仍待验。

本轮 GOPROXY=off，测试进程 PATH 排除 WindowsApps。go test ./... 仅 TestScreenCapturePrimary 的 BitBlt 和 TestEndToEndControlPlaneAndDaemon 截屏 HTTP 502 失败，需可交互桌面重验。仅跳过这两项复跑通过。node --test web/*.test.mjs 31/31、npm.cmd --prefix web run build、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，Go 用户目录版本缓存拒写警告。日志见 bin/r18full.log、r18rest.log、r18web.log、r18build.log、r18vet.log、r18linux.log。

## 1.8c 模型监控与升级回退 · 2026-12-28

本地专项通过，全量回归有两项桌面环境失败。服务端、agentd、Makefile、构建与发布脚本默认值、Web 包、锁文件和 App 版本提示统一至 1.8.0。未发布、未部署。

| 验收项 | 操作与口径 | 实现及实测 |
|---|---|---|
| 用户、模型、时间 | 任务中心 → 模型监控，默认最近 7 个 UTC 日，改起止日期后刷新，含首尾，最多 31 天。每个模型名一组，同名供应商合并。按消息创建或巡检开始时间归组，超过五万条报错，不截断展示 | TaskCenter.tsx → ModelMonitor.tsx → 登录态 GET /api/v1/monitor → internal/server/api/monitor.go、internal/store/monitor.go。会话所属用户和 trace.Owner 同时匹配，巡检同样双重校验。ScheduleHTTP 实测另一用户读空、改价失败、越权参数拒绝、过去日期空结果 |
| 首字、阶段、成功与超时 | 发起对话或项目 AI 后刷新。按实际尝试次数计算成功率、超时率，取消计入分母，熔断跳过不计。协议兼容降级算同一次。调用耗时逐次平均，准备、首字、全程按每步末次模型归属，包含此前重试等待，首字只平均有值样本。非流式取完整文本返回时间 | 复用 agent/recovery.go 的 ModelTrace，agent/stream.go 另记巡检分析，无提示词或回答。TestMonitorRetriesAndMissingUsage 验证超时、取消、恢复探测、熔断与阶段归属。删除会话后相应对话退出统计。范围限保存了追踪的 Remote Agent 对话和新增巡检分析，不含外部原生 CLI 或供应商账单 |
| Token、缓存、价格 | 输入未缓存、缓存、输出三种人民币单价（每百万 Token），保存后按当前价格回算。缓存属于输入，缺缓存时仅同价或输入为零可估算。未知和部分未知分别标明，无价格不计成本 | POST 同路径只允许本人区间内模型。v14_test.go 的 ScheduleHTTP 通过本机双 WS、SQLite、模拟 HTTP 模型验证输入 10、缓存 2、输出 5，单价 2/1/4 得 0.000038 元，重复保存、负价拒绝及巡检后两次可计费。web/monitor.test.mjs 覆盖未知、零值和部分样本 |

### 本地回归

工作树 bin/go-cache、bin/tmp16c，GOPROXY=off。首次 go test ./... 遇 Windows 商店 pwsh 无法启动（bin/c18full.log）。仅在测试进程 PATH 排除 WindowsApps 后，全量重跑仅 TestScreenCapturePrimary 的 BitBlt 和 TestEndToEndControlPlaneAndDaemon 的截屏 HTTP 502 失败（bin/c18retry.log）。仅跳过这两项复跑通过（bin/c18rest.log）。追加日期与非法价格断言后专项 go test -v ./internal/server/api -run 'TestMonitor|TestV14FeaturesEndToEnd/ScheduleHTTP' 通过（bin/c18target.log）。

node --test web/*.test.mjs 31/31、npm.cmd --prefix web run build（大分块提示）、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存拒写提示。见 bin/c18web.log、c18build.log、c18vet.log、c18linux.log。未验可交互 Windows 截屏、手机浏览器、真实网络重连、真实供应商用量、PostgreSQL、Linux 实机及生产数据升级回退。

### 1.7 → 1.8 升级与回退

1. 停止接收任务，升级已有 1.8 预览版时先暂停计划、等待或取消在途任务。停止服务，保存原二进制、Web、配置、设备配置和历史目录。SQLite 使用一致性备份并核对完整性，PostgreSQL 使用 pg_dump 并在隔离库验证可恢复。
2. 更新服务端、Web 和执行端。先单实例启动，internal/store/store.go 自动执行 tasks.go 和 monitor.go 的幂等建表，检查 schedules、service_health、model_prices、diagnosis_usage 和 diagnosis_owner 索引。旧消息不重写，缺少追踪的历史无法补算。巡检计量独立保存，暂无自动清理。核对旧会话、用户隔离、价格保存后刷新，再逐个确认计划与授权。
3. 回退时暂停所有计划，处理未完成实例，停止新服务并另存当前数据。恢复匹配的旧版程序、资源、配置与升级前数据库快照，核对会话和权限后开放服务。恢复快照会丢失升级后写入，先核对增量并留存。不要让旧版重试新工作流，不在线删表。再次升级前核对已执行任务，避免重复补跑。

## 1.8b 服务巡检与工作报告 · 2026-12-28（本地模拟）

入口在任务中心 → 定时任务与工作流 · 巡检与报告。选择本人授权设备项目会话、时区、每天或工作日和时间，选择一种独立步骤后确认启用。也可输入“每天09:00 服务巡检”或“工作日18:00 工作报告”生成草案。刷新历史 → 查看运行结果 → 进度日志。沿用 1.8a 的补跑、暂停和取消规则。

| 验收项 | 操作和实现 | 证据与限制 |
| --- | --- | --- |
| 授权服务巡检 | web/src/Schedules.tsx、scheduleDraft.ts → /api/v1/schedules → internal/server/api/schedules.go、tasks.go。先将项目测试命令配置为用户信任的只读服务探针。每次复核所有者、操作权限、项目摘要和设备策略，通过原有 shell.exec 审批链执行。退出 0、无标准错误且标准输出仅为 UP 表示健康，DOWN、TIMEOUT、REFUSED、HTTP_5XX、TLS_ERROR 表示异常 | TestV14FeaturesEndToEnd/ScheduleHTTP 使用本地 HTTP、WS 执行端和回显模拟信号，覆盖跨用户拒绝、健康和超时。TestServiceSignals 覆盖取消、截断、错误和非法输出。审批失败、断线无结果或信号不合规只记录任务失败，不改变服务状态。没有新增服务器 URL 探测入口。脚本的实际目标和只读性由配置者保证，勿输出密钥 |
| 仅异常时 AI 分析 | 选择“服务巡检 · 仅异常时 AI 分析”。internal/server/agent/stream.go 仅发送白名单异常码和固定问题至绑定的项目模型，复核模型及端点，无工具、会话历史、脚本或原始日志。建议最多 500 字，分析失败保留异常 | ScheduleHTTP 验证本地假模型收到 TIMEOUT 并返回建议。TestServiceSignals 验证关闭 AI 时异常也不调用。web/schedule.test.mjs 覆盖草案分类。每次明确异常均可分析，无法仅凭信号确定根因 |
| 恢复及通知 | 同一计划和项目会话让探针先报 DOWN 再报 UP。internal/store/tasks.go 在任务保存事务中更新 service_health，按用户、计划、设备、会话和项目摘要隔离。internal/server/api/notifications.go 复用通知设置、免打扰、去重和登录后任务链接。健康静默，异常和恢复分别通知 | TestServiceRecovery 覆盖 SQLite 重开、跨用户、旧样本、重复保存和连续健康。TestNotificationDelivery 用本地模拟传输检查六渠道异常、恢复和报告去重。按入队时间判定新旧。免打扰期不补发，未设置渠道时仅保留本地记录 |
| 周期工作报告 | 选择“工作报告 · 本人近 24 小时”。WorkReport 统计该用户所有项目在入队前 24 小时内创建的后台任务，排除本次报告，按查询时完成、失败、取消、待确认、其他状态汇总。无需模型，通知只携带标题和详情链接 | ScheduleHTTP 验证报告入队执行，TestServiceRecovery 核对时间范围、本人隔离、自排除和事件。报告依赖所选项目授权，统计不含普通聊天，工作日和夏令时切换仍固定回看 24 小时 |

启动时自动创建 service_health，旧任务缺少新字段仍可读取。回退前停用或删除新计划并处理在途实例，备份数据库，旧版本保留该表。版本号随 1.8 里程碑统一更新。未验证真实探针、人工审批、真实模型与通知投递、手机浏览器、跨网络断线、PostgreSQL 或 Linux 实机。未部署、未发布。

本地验证通过专项 Go 测试（bin/b18target.log）、node --test web/*.test.mjs（30/30）、npm.cmd --prefix web run build（有大分块提示）、go vet ./...、git diff --check。Linux amd64 CGO_ENABLED=0 的 go build ./... 退出 0，用户目录 Go 模块版本缓存提示拒写。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 截屏失败及关联 HTTP 502 未通过（bin/b18final.log），只排除这两项复跑通过（bin/b18rest.log）。

## 1.8a 定时任务与工作流 · 2026-12-28

| 项目 | 操作与实现 | 本地证据及限制 |
| --- | --- | --- |
| 定时管理、停启 | 在任务 → 定时任务与工作流，选本人设备项目会话，确认创建、编辑并启用、暂停、恢复、删除。web/src/TaskCenter.tsx、Schedules.tsx → GET/POST /api/v1/schedules → internal/server/api/schedules.go | TestV14FeaturesEndToEnd/ScheduleHTTP 覆盖未确认拒绝、越权、重复创建、编辑、旧版本冲突和停启删除。候选取最近 100 个会话，每人最多 50 个计划。暂停和删除阻止后续触发，已排队实例从任务中心另行取消 |
| 时区、补跑和防重 | cmd/server/main.go 启动时及每 15 秒扫描。填 IANA 时区与 HH:mm，每日或周一至五。新建、更新、恢复从下一次开始。停机错过默认跳过，可选补最近一次。按当地日期去重，夏令时缺失分钟按错过处理 | TestScheduleCalendar 验证上海、纽约夏令时前进及回拨、周末和无效时区。TestScheduleRestart 实测 SQLite 重开、跳过、跨日补跑、旧版本重复提交、跨用户删除拒绝。internal/store/schedules.go 在同一事务中推进版本并写唯一任务，沿用单服务进程任务队列，不保证外部副作用恰好一次 |
| 历史与取消 | 刷新计划查看最近 20 次触发或跳过，点运行结果查看步骤、耗时和日志。internal/server/api/tasks.go、web/src/taskPlan.ts 沿用后台任务检查点和中断确认。执行期间固定工作流，不允许通用步骤编辑 | ScheduleHTTP 读取入队记录至完成并经 HTTP 取消暂停实例。长停机仅记录最近一个错过日期。删除计划后任务中心仍有独立记录 |
| 中文草案与复用 | web/src/scheduleDraft.ts 在浏览器解析“工作日下午3点半运行测试”“每天 09:30 汇总昨日变更”。核对脚本或 AI、设备、时间后确认。复用工作流复制为新草案 | web/schedule.test.mjs 覆盖脚本与 AI 区分、非法时间及失败显示。规则限每天或工作日及数字时间，非任意自然语言。草案不自动提交 |
| 脚本、AI、多设备与权限 | 每步可换设备及项目。脚本限项目 Build/Test，走 ExecuteTool 和原审批审计。AI 走项目模型与 RunAgentTurnWithAttachments。创建和恢复核对所有者，执行时重新校验会话、设备、操作权限、项目摘要、模型 ID、名称和地址摘要。名称和 AI 指令拒绝部分常见密钥格式，禁止填入机密 | ScheduleHTTP 在临时目录、本地 SQLite 和两条本机 WS 执行端连接上，执行第一设备 echo 测试命令，再由第二设备项目会话调用本地 HTTP 模拟模型，核对目标会话、请求及完成状态。使用测试策略，未实测人工审批、真实模型和跨物理设备网络 |
| 依赖与失败策略 | 1–12 步按序执行，每步可依赖一个前序成功步骤。默认失败停止，可选继续独立步骤，依赖失败则递归跳过。继续后总结果保留失败 | TestScheduleDependencies 覆盖依赖传递、独立会话切换、失败停止与最终状态。ScheduleHTTP 拒绝自依赖 |

升级时 internal/store/tasks.go 通过启动建表新增 schedules，旧任务无工作流字段仍按原逻辑运行。回退前先停用全部计划，等待在途实例结束或取消，备份数据库。旧服务无法执行新工作流，不要让旧服务恢复或重试这些实例。版本元数据留待 1.8 里程碑统一更新。PostgreSQL、Linux 实机、手机浏览器、实际断网与进程崩溃恢复待验。未发布或部署。

本地验证使用工作树 bin/go-cache、bin/tmp16c。npm.cmd --prefix web run build、node --test web/*.test.mjs（29/29）、go vet ./...、git diff --check 通过。Linux amd64、CGO_ENABLED=0 的 go build ./... 退出 0，用户目录模块版本缓存提示拒写。完整 go test ./... 仅 TestScreenCapturePrimary 的 Windows BitBlt 截屏与 TestEndToEndControlPlaneAndDaemon 关联 HTTP 502 失败（bin/sall2.log）。仅排除上述两项复跑通过（bin/srest.log）。本轮专项结果见 bin/starget.log。

## 1.7-review · 2026-12-28

本轮按下方各单元操作步骤核对 App.tsx 入口、设备协议和测试。版本更新至 1.7.0，覆盖 cmd/server、cmd/agentd、Makefile、scripts/build.ps1、scripts/release.ps1、Web 包及锁文件、版本输入提示。README 补充升级与入口。本轮无新增迁移，未发布。

| 项目 | 复验路径与结果（Windows amd64，专项 -count=1） |
| --- | --- |
| 1.7a | TerminalPanel → 独立 WS → wsclient。TestTerminalNativeConsole、LocalProcess、ReplayTakeover、Grant、EmergencyStop、PolicyAudit、WebSocket、Daemon 均通过。Linux PTY、手机选区、实际 Ctrl+C 中断与托盘确认待验 |
| 1.7b | ProjectFiles → 项目工具 → executor/project.go。TestProjectJournal、TestV14FeaturesEndToEnd 通过，覆盖非 Git 历史与冲突。任务批量操作沿用前端测试，跨文件部分成功限制仍在 |
| 1.7c | ProjectGit → confirmedGit → 项目 Git 工具。TestProjectGit 临时仓库与本地远端通过，前端确认与草稿测试通过。未接真实模型或外部远端 |
| 1.7d | ScreenControlModal → screenStream.ts → screen_api.go。修复异常偏移、缺 ID 的局部帧被接受及取消后仍复用 204 的问题。screenStream.test.mjs 新增拒绝与取消用例。TestFrameRecovery、TestScreenCaptureDedupAndPolicyGates、TestScreenAuditPrivacy、TestHubInputGrantLifecycleOverWS 通过，实机截屏失败见下 |
| 1.7agents、history | AgentCenter → 设备 localagents。TestProbeLayouts、TestCatalogIsolation、TestHistory、TestAgentCenter 通过。按 AGENT-MATRIX.md 核对六家，agy 仅摘要，Valimart 独立库，管理标记共用逻辑 |
| 1.7chat、connect | TestChat、TestACP、TestAgentCenter/NativeWeixin 通过。Codex、Claude、Pi 使用假 CLI，OpenCode、agy、Valimart 使用模拟 ACP，微信为本地模拟。新建、指定 ID 续聊、取消、撤权的覆盖范围见矩阵与 channels-review |
| 1.7install、accept | TestSignedInstall 通过，六家签名夹具，Codex 另有设备链路。真实渠道需预置，Pi 多文件 npm 包不可用。未安装真实 Agent，未验真实登录、审批、微信和 Linux 运行 |

本地日志在 bin/review17*.log。target 专项通过，node --test web/*.test.mjs 28/28，npm.cmd --prefix web run build 通过（大包提示），go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./... 退出 0（模块版本缓存拒写提示），git diff --check 通过。go test ./... 退出 1，TestScreenCapturePrimary 的 BitBlt 失败，TestEndToEndControlPlaneAndDaemon 截屏同因返回 502，后续步骤未覆盖。需在有可捕获交互桌面的 Windows 环境复跑两项，未确认具体桌面状态。手机浏览器手势、剪贴板、跨机传输、PostgreSQL 未实测。

## 1.7d 授权屏幕预览 · 2026-12-28

| 验收项 | 实现与范围 | 本地证据 |
| --- | --- | --- |
| 自适应、高清、统计 | ScreenControlModal → captureScreen → 原截屏审批和设备策略。自适应按容器宽度、像素比和上帧耗时选 640–1920px、质量 55/70/82。高清请求上限 3840px、质量 92，实际受设备和载荷限制。统计请求至绘制耗时、近 10 秒绘制 FPS、累计图片正文流量，不含协议和设备上行 | web/screenStream.test.mjs 测自适应、固定档、高清。TestScreenCaptureDedupAndPolicyGates 覆盖 HTTP、WS、策略、去重及审计 |
| 变化区域与重连 | 已授权图片 GET 使用 delta=1、X-Frame-Base。服务端按设备缓存最多 8 份各 4 MiB 以内的 JPEG。相同帧 204，小变化发送带偏移的 PNG，尺寸变化、缓存失配或收益不足回整帧。浏览器校验帧标识与边界，错误后重新取整帧。设备至服务端沿用 JPEG 和原整帧去重 | TestFrameRecovery 检查重复、跨设备、局部、失配、坏图与尺寸变化。HTTP 测试补充所有者策略下图片访问 403。前端模拟画布测试错帧、越界、取消和重连 |
| 后台、单飞、移动与手机 | 自动刷新默认关闭，开启后 1.5 秒轮询，隐藏中止，恢复重取。单飞覆盖取图和解码。移动间隔 100ms 且在途丢弃。手机 1–4 倍缩放、滚动查看，鼠标授权后可切换相对触控板，轻点单击 | 前端隐藏、重入、移动限速与授权测试。TestHubInputGrantLifecycleOverWS 验证授权生命周期 |
| 文本剪贴板 | 仅活跃授权持有人逐次确认读取本机纯文本，最多 1024 个 UTF-16 单元，预览后手动发送到远端焦点窗口。无后台同步，不读取远端剪贴板。输入审计隐藏正文 | TestScreenAuditPrivacy 与前端授权过期、非本人、未激活测试 |
| 拖放 | 激活控制后单文件拖入画面，确认目标目录，首个授权根或通配根时指定路径。最大 32 MiB，复用 fs.write_base64 审批与路径检查，768 KiB 分块，首块不覆盖，取消可能留下部分文件。短文件审计也隐藏载荷 | TestFileManagerOpsAndChunking、TestScreenAuditPrivacy、前端文件名拒绝、分块追加及取消测试 |

本地执行使用工作树 .cache/go-cache、bin 临时目录及不含 WindowsApps 的进程 PATH。Go 四包专项通过（bin/screen17specific.log），node --test web/*.test.mjs 27/27（bin/screen17web.log），npm.cmd --prefix web run build 通过（大包提示），go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./...（模块版本缓存拒写提示）、git diff --check 通过。go test ./... 未全绿（bin/screen17final.log），TestScreenCapturePrimary 报 BitBlt 失败，TestEndToEndControlPlaneAndDaemon 关联截屏 502。真实交互桌面、手机浏览器手势、系统剪贴板权限、人工审批与跨机传输、实际带宽及 Linux 运行未验。无数据库迁移，版本随里程碑更新。

## 1.7c 项目 Git · 2026-12-28

| 验收项 | 入口和范围 | 本地证据 |
| --- | --- | --- |
| 授权、状态、分支、历史 | App.tsx → 项目会话 Git → ProjectGit.tsx → tool-run → fs.project_read / fs.project_change → project.go、git.go。要求独立仓库根目录，变更沿用高风险审批与全控例外。审计沿用路径、动作、ID 和摘要。历史最近 40 条 | TestV14FeaturesEndToEnd/ProjectHTTP 走 SQLite、HTTP、WS，查看者 403、授权状态返回、无有效预览提交 409。TestProjectGit 创建并切换分支，核对历史与状态，拒绝读接口变更、选项注入、异常配置和取消请求 |
| Diff、AI Review、提交说明、冲突分析 | 可分别查看工作区和暂存区。Review 合并两份 Diff，说明只取暂存区，冲突分析使用合并 Diff。生成当前会话草稿，用户检查后发送。敏感路径拒绝，常见密钥模式脱敏，单次输出 192 KiB，草稿限前 12000 字符 | TestProjectGit 临时仓库制造真实合并冲突，检查冲突内容、暂存 Diff、脱敏与敏感路径拒绝。web/gitActions.test.mjs 检查空内容拒绝与截断。模式脱敏无法识别全部敏感文本，真实模型未调用 |
| 确认提交和推送 | 设备 Git 需仓库本地作者配置，本机先暂存。确认框列出分支、说明及文件或目标和提交 ID。复核状态、暂存对象或目标版本。仅支持项目内绝对路径裸仓库 origin，无强推，禁网络协议、钩子、外部配置和自定义过滤器 | TestProjectGit 只在临时仓库提交，验证旧版本和重复请求拒绝、网络地址拒绝、本地假远端分支 ID 一致。gitActions.test.mjs 覆盖取消、确认、断线不重试。断线后重连手动刷新，外部进程在校验后并发修改仍有竞争窗口 |
| Worktree | 列表、从当前 HEAD 创建分离工作树、移除干净工作树，限定项目内 ra-wt-短名 | TestProjectGit 验证越界拒绝、创建、列表、脏目录拒删及恢复干净后移除 |

本地专项通过（bin/git17final.log）。node --test web/*.test.mjs 21/21，npm.cmd --prefix web run build 通过，有大包提示。go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./...、git diff --check 通过，Go 模块版本缓存有拒写提示。go test ./... 首次另遇商店 pwsh 不可执行，测试进程 PATH 排除 WindowsApps 后仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 BitBlt 与关联 502 失败（bin/git17retry.log）。最终推送重放和脏工作树检查改动后复跑专项、vet 与交叉编译。真实浏览器交互、人工审批、断网重连、Linux 运行和 PostgreSQL 未验。无需迁移，版本随里程碑更新。未操作真实远端、部署或发布。

## channels-review · 2026-12-28

| 范围 | 操作与本地证据 |
| --- | --- |
| wx-core | internal/server/weixin/message_test.go 与 api/weixin_http_test.go 使用本地 HTTP 模拟扫码、轮询、上下文回复和重放。最大 uint64 消息 ID 的字符串和数字形式均保留精度。 |
| wx-chat | web/src/WeixinSettings.tsx 增加选设备、切换与继续指引。设置 → 机器人渠道 → 个人微信，选择本人设备扫码、私聊配对、网页核对并选项目。pairMock 调用相同 API，testWeixinChat 验证 Remote Agent、长答、停止和审批。 |
| agents-index | 设备详情启用中心后按项目查看历史和管理别名。TestProbeLayouts、TestHistory、TestAgentCenter 覆盖探测、六家样例、共享用户拒绝与历史管理。详见 [矩阵](AGENT-MATRIX.md)。 |
| agents-chat、agents-more | TestAgentCenter/NativeWeixin 在 Windows 经模拟 iLink → Go HTTP → SQLite → WS → 假 CLI。发送「设备」「切换 1」「Agent列表」，逐家切换后发送两轮，12 轮均经审批并收到 hello。Codex 另测「新建」「继续 2」。每轮重复相同 ID、其他发送者停止和审批中切换均未产生第二个审批。TestChat、TestACP 单独核对指定 ID、取消和重开。 |
| 撤权 | internal/server/api/weixin_chat.go 在加密映射中保留原授权会话，列表、切换、执行和回复前复核。旧派生会话按同设备同项目完整配置匹配，配置变化可能需重新授权。关闭中心后继续与发送均拒绝，恢复中心后删除原授权会话，派生会话仍被拒绝。无 DDL，沿用 1.6.0 元数据。 |
| agents-install | 设备卡片预览 → 本机批准 → 复检。TestSignedInstall 六家签名夹具，Codex 另走 HTTP 和 WS。真实安装渠道待管理员预置，条件见 1.7install。 |

前端构建、12 项 Node 测试通过。工作树 bin/go-cache 和 bin/tmp16c 用作 Go 缓存与临时目录，测试进程 PATH 排除 WindowsApps。go test -count=1 ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 失败及截屏 502 未通过，见 bin/channels-final.log。手机实机、真实微信、厂商 CLI 和账号、官方安装包、桌面确认、Linux 实机、ARM64、PostgreSQL 未验。

仅跳过上述两个截屏测试后通过（bin/channels-rest.log）。go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录 Go 模块版本缓存写入被拒。

## 1.7accept 六家 Agent 验收 · 2026-12-28（本地模拟通过）

逐家能力和依赖见 [验收矩阵](AGENT-MATRIX.md)。设备本人启用中心，选择授权项目，进入原生对话与历史。逐轮确认新建、继续，输出期间编辑下一条草稿并停止，刷新后继续同一记录。检查共享账号拒绝、归档恢复和安装复检。

| 验收项 | 实现和证据 |
| --- | --- |
| 检测及历史 | internal/agent/localagents 的 TestProbeLayouts、TestHistory 覆盖双平台布局、六家临时历史和项目限制 |
| 原生生命周期 | TestChat、TestACP 六家假进程验证创建、继续、输出期间取消、按原键重开。testdata/fake.go 增加 Pi、Claude 等待分支 |
| 停止和隔离 | web/src/NativeChat.tsx、nativeSession.ts 状态及停止只发送操作、请求键、项目和厂商，避免长草稿触发请求上限。internal/server/api/native.go 拒绝厂商错配，兼容旧端省略厂商。nativeSession.test.mjs 和 TestAgentCenter 覆盖请求字段、跨厂商停止 404、原键保留、共享用户拒绝 |
| 管理和安装 | TestAgentCenter 增测 Pi 取消置顶、恢复后别名保留。TestSignedInstall 六家签名夹具，Codex 假包走 HTTP 和 WS，真实渠道待配置 |

npm.cmd --prefix web run build、node --test web/*.test.mjs（12 项）、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块缓存写入被拒。首次 shell 测试无法启动 WindowsApps 的 pwsh，仅在测试子进程 PATH 排除 WindowsApps 后重跑。go test ./... 仅 TestScreenCapturePrimary、TestEndToEndControlPlaneAndDaemon 因 BitBlt 和截屏 502 失败（bin/accept-final.log），只跳过该两项后通过（bin/accept-rest.log）。沿用 1.6.0 元数据，无迁移。真实厂商、Linux 运行、手机、桌面审批、ARM64 和 PostgreSQL 未验。

## 1.7connect 三家原生会话 · 2026-12-28

设备本人启用 Agent 中心，选择授权项目，在设备端登录对应 CLI 并保留本机逐轮确认。设备详情 → Agent 中心 → 刷新状态 → 原生对话与历史，发送首条消息，核对回答、停止、刷新后从原历史继续。微信配对并授权项目后发送「Agent列表」「切换 opencode」「切换 antigravity」或「切换 valimart」，再发正文，可用「新建」「继续 序号」「停止」。

| 项目 | 实现及本地验收 |
| --- | --- |
| OpenCode | internal/agent/localagents/probe.go、acp.go、history_sql.go。仅使用 OpenCode CLI 与 .local/share/opencode/opencode.db。TestACP/opencode 模拟新建、list、load、两段回答及 cancel。 |
| Antigravity CLI | agy acp 对应 .gemini/antigravity-cli/conversation_summaries.db。TestACP/antigravity 模拟新建、list、resume、prompt、cancel，历史仍只展示摘要。 |
| Valimart Harness | 复用 Windows Programs/Valimart Harness 5/valimart.exe、旧版 Programs/Valimart Harness/opencode-cli.exe 和受信 valimart 探测。仅认 Valimart 身份与 .local/share/valimart-harness/opencode.db。TestACP/valimart 验证 load、取消及拒绝 OpenCode 身份。opencode-local.db 只读，无法确定路由时在本机继续。 |
| 授权和隔离 | chat.go 在设备上用历史键反查原生 ID 与项目，三家同名同 ID 夹具验证键隔离、跨设备拒绝、撤权拒绝。ACP 不提供文件和终端客户端能力，对权限请求回复取消。运行依赖原生权限策略和本机确认。别名、置顶、归档和恢复沿用 1.7history 本系统元数据。 |
| 网页及微信 | web/src/AgentCenter.tsx、AgentHistory.tsx、NativeChat.tsx、internal/server/api/weixin_chat.go 复用 1.7chat。TestAgentCenter 经 HTTP、SQLite、设备 WS 和假 agy 验证共享用户拒绝、创建和原 ID 继续，NativeWeixin 经 iLink mock 验证切换及两轮审批回复。OpenCode 和 Valimart 由设备端夹具覆盖。nativeSession.test.mjs 检查三家同 ID 的浏览器存储隔离。 |

兼容条件按能力判定。--version 须可解析，--help 须列出 acp，initialize 须返回 ACP 1、可识别的 agentInfo.name 及 loadSession 或 sessionCapabilities.resume。提供 list 时最多核对 50 页。模型留空使用本机默认，指定模型需 session/set_model。CLI 使用默认用户数据目录，登录依赖本机持久化配置。若缺能力、身份不明或未能复核落盘记录，请查阅历史并在本机继续。未新增数据库迁移，版本沿用当前里程碑。

本轮 Windows 临时 HOME 和假 CLI 验证通过。npm.cmd --prefix web run build、node --test web/*.test.mjs（11 项）、go vet ./... 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录 Go 模块元数据缓存提示写入被拒。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 BitBlt 截屏失败及 HTTP 502 失败，见 bin/connect-all.log。

仅跳过上述两项复跑 go test ./... 通过，见 bin/connect-rest.log。git diff --check 通过。

外部待验包括三家真实发行版的 ACP 名称、版本和能力字段、登录、模型切换、落盘时机、实际权限策略、Windows 托盘、Linux 实机、手机浏览器、真实微信、PostgreSQL。此次未启动真实 Agent 或访问真实历史。

## 1.7chat 原生对话 · 2026-12-28（本地模拟通过）

| 验收项 | 实现与复验证据 |
| --- | --- |
| 新建和继续 | internal/agent/localagents/chat.go 使用可信 CLI 路径及工作目录。Codex exec --json 和 exec resume 指定 UUID，Claude -p stream-json 和 --resume，Pi RPC prompt、get_state 和已核验的 --session 文件，Pi 禁用工具和扩展。消息用标准输入，模型用受限参数。成功后复查 JSONL，设备、提供方、来源、原生 ID 和目录合成历史键。TestChat 在临时 HOME 编译 testdata/fake.go，三种协议分别验证首次与第二次参数、原文、返回键、越界目录、跨设备、无效模型和找不到会话时拒绝。 |
| 授权与审计 | 设备本人在策略中启用 Agent 中心。私有 agents.chat 经高风险审批策略，每轮另需本机 ConfirmLocal，缺少托盘确认能力拒绝执行。TestAgentCenter 覆盖共享操作者 403、撤权、本机确认缺失、审批及审计无提示词或回答。测试中本机确认用钩子模拟。 |
| 网页与恢复 | 设备详情 → Agent 中心 → 原生对话与历史，选择授权目录、填写可选模型，直接新建或打开历史详情续聊。NativeChat.tsx 通过 POST /api/v1/devices/{id}/agents/chat 的 start、status、stop 获取脱敏快照，约 700 ms 轮询。Codex 按已完成回答项更新，Claude 和 Pi 按文本增量更新。标签页 sessionStorage 仅记作用域和轮次键。nativeSession.test.mjs 验证隔离和停止后保留原会话。TestAgentCenter 经 HTTP、SQLite、WS 和假 Codex 验证中途快照、停止、重连后读取已完成轮次。 |
| 幂等、互斥与取消 | 用户、设备与请求键派生审计调用 ID，同键同参复用，参数冲突和并发续聊 409。服务端按会话互斥，设备按提供方与原生 UUID 加锁。TestChat 验证收到片段时并发拒绝和取消假进程，TestAgentCenter 覆盖 HTTP 重放和冲突。服务进程最多缓存 512 轮，完成后保留一小时，回答上限 128 KiB，提示词 8000 字节。服务重启后通过设备历史恢复已落盘对话，运行快照仅在当前服务进程有效。 |
| 微信 | 沿用 wx-chat 配对和项目授权，默认 remote。「Agent列表」「切换 codex」「切换 claude」「切换 pi」「切换 remote」「新建」「会话列表」「继续 2」「状态」「停止」。切换提供方后首条文字触发新建，沿用本机默认模型。映射加密保存，首次执行结果不明时需核对历史并显式新建。TestAgentCenter/NativeWeixin 以 iLink HTTP mock 验证配对、切换 Codex、两轮审批、假 CLI 回复、新建和继续原会话。 |

### 复验与遗留

- 工作树 bin/go-cache、bin/tmp16c 用作 Go 缓存和临时目录，测试进程 PATH 排除无法执行的 WindowsApps 别名。go test ./internal/agent/localagents ./internal/server/api -run "^(TestChat|TestAgentCenter)$" -count=1 -v 通过，见 bin/chat-target.log。
- go test ./... 有两项失败，TestScreenCapturePrimary 的 Windows BitBlt 失败，TestEndToEndControlPlaneAndDaemon 的同一截屏请求返回 502，见 bin/chat-final.log。仅跳过这两项复跑成功，见 bin/chat-rest.log。git diff --check、go vet ./...、npm.cmd --prefix web run build、node --test web/*.test.mjs（11 项）通过。Linux amd64、CGO_ENABLED=0 的 go build ./... 退出 0，Go 提示用户目录模块元数据缓存写入被拒。
- 真实 CLI 版本、账号与厂商历史变体、原生审批及托盘交互、微信实号、手机浏览器、执行中设备长断网、Linux 实机及 PostgreSQL 待验。微信全链路模拟使用 Codex，Claude 和 Pi 由设备端协议夹具覆盖。沿用现有版本元数据。

## wx-chat 个人微信对话 · 2026-12-28（本地模拟通过）

### 配置与复验

1. 默认关闭。打开系统设置 → 个人微信机器人，选择本人未暂停的设备并获取二维码，用微信扫码确认。如需验证码，在页面输入。二维码过期可重扫，已绑定账号失效时先解绑。选择的登录设备须持续有效。微信工具调用跟随目标设备的权限，完全控制也适用于已绑定的微信，交互终端仍需独立授权。
2. 连接后可新建项目会话，指定授权目录及可用模型。生成配对码，3 分钟内向该机器人私聊发送完整配对码。将私聊收到的核对码填回网页，核对发送者，勾选允许读取历史及继续操作的项目会话，点击确认本人并授权。可选多台本人设备，最多 10 条，初始使用首个勾选项。每个机器人绑定一个站内用户和一个微信发送者。更换账号需解绑，调整范围可在空闲时使用「管理授权」。
3. 发送「帮助」「设备」「切换 1」「会话列表」「继续 1」「新建」「状态」「停止」。设备序号对应授权的设备和项目会话组合，新建复制当前项目配置，含初始授权在内最多 100 条。直接发送普通文本（最多 8000 字节），单独发送「继续」可接着执行当前任务。设备策略要求审批时，回站内或设备确认。停止后核查已执行操作。解绑取消在途轮次、删除本地渠道与映射，保留站内会话和去重记录。

| 能力 | 实现 | 自动验证与边界 |
|---|---|---|
| 扫码、状态、解绑 | web/src/App.tsx、WeixinSettings.tsx，internal/server/api/weixin.go，Go barcode v1.0.2 本地生成 PNG | 模拟登录返回 PNG，轮询和注销通过。前端构建通过，手机交互及扫码可读性待验 |
| 本人确认和隔离 | internal/server/api/weixin_chat.go、internal/server/weixin/message.go。生成间隔 30 秒，私聊和网页核对各限 5 次，待配对仅驻内存 | weixin_pair_test.go、weixin_chat_test.go、message_test.go 验证过期、限速、单次消费、错误核对码、跨用户确认、其他发送者、群聊过滤和非法项目 |
| 会话与恢复 | internal/store/weixin.go 启动新增 weixin_chats，按绑定 ID 关联，按用户加密，更新比对旧密文。沿用 wx-core 消息占位。回退前解绑，旧版本可保留空表 | SQLite 重建渠道后继续选中会话，重放相同消息未重复回复。断电可能漏答，创建会话后映射写失败可能留下站内会话。配对期间需同一服务实例 |
| 双向对话及命令 | internal/server/api/weixin_worker.go、weixin_chat.go，internal/server/agent/runner.go、recovery.go | attachment_test.go 和 weixin_chat_test.go 走模拟 iLink 收发、实际 HTTP 站内接口和本地模型，验证命令、回复上下文、1801 字三段、阻塞模型停止、删除会话拒绝 |
| 权限与审批 | 每轮校验本人、角色、设备、项目、模型。微信禁用 MCP，设备工具与网页使用同一策略，保留设备本地要求及审计 | 模拟模型请求 fs.list，验证全控直接放行，关闭全控和只读放行后出现 pending，微信发送批准后仍待审批。真实设备审批及执行待验 |

专项 go test ./internal/server/api ./internal/server/weixin -run 'TestAttachmentUploadAndMultimodalTurn/Weixin|TestDirectText|TestWeixinPairLimits' -count=2 通过。npm.cmd --prefix web run build、Node 既有四文件 9/9、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入被拒。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 与截屏 502 失败（bin/wx-chat-all.log），补充审批断言后排除这两项回归通过（bin/wx-chat-rest.log）。真实微信、手机、外网、真实模型、交互桌面、Linux 实机、PostgreSQL、断电及多实例切换未验。版本随里程碑更新，原生 Agent 对话归后续单元。

## wx-core 个人微信 iLink 服务端 · 2026-12-28（本地 HTTP 模拟通过）

默认关闭。每位站内用户绑定一个机器人和一台本人设备。沿用稳定的服务端 SecretKey，internal/store/store.go、weixin.go 启动增建 weixin_accounts、weixin_claims，SQLite 实测，PostgreSQL 待验。回退前先解绑，保留表和去重记录。版本随里程碑更新。

| 能力 | 操作与实现 | 本轮证据 |
|---|---|---|
| 鉴权和扫码 | internal/server/api/server.go、weixin.go。登录后 GET /api/v1/weixin 查 status、bound、device_id。POST 同路径传 action=login 和 device_id，使用 qrcode_img_content 生成二维码。POST action=poll，可带 verify_code，按状态继续轮询。未绑定 expired 重发 login | attachment_test.go 的 Weixin 子测试和 weixin_http_test.go 走注册、配对、HTTP 设置接口和模拟 RoundTripper。未登录 401、非所有者 403、他人状态隔离、过期重扫、scaned、确认和重复登录 409 通过 |
| 协议与网络 | internal/server/weixin/client.go 固定 ilinkai.weixin.qq.com HTTPS，复用 dialPublic，禁止代理、重定向。检查登录 POST、状态 GET、getupdates 和 sendmessage | 模拟验证版本 2.4.10、132106、认证头、随机 UIN 编码、空列表、查询转义和伪造 baseurl 拒绝。仅支持 GOAL 固定主机，其他分流域名拒绝 |
| 凭据和恢复 | API 按用户派生 AES-GCM 密钥，绑定记录参与认证，账号 ID 索引和消息键使用 HMAC。二维码仅在内存中。重建服务组件后继续读取加密游标 | 同一 SQLite 库重建微信组件，验证游标、令牌无明文、换绑密文 decrypt_failed。测试使用 weixin_export_test.go 注入模拟传输和处理函数 |
| 单消费者和去重 | internal/server/api/weixin_worker.go、internal/store/weixin.go。机器人唯一约束，60 秒数据库租约，长轮询上限 45 秒。处理前按机器人、发送者和完整消息 ID 唯一占位，整页处理后保存游标 | 第二租约和重复绑定被拒，重启重放 uint64 最大 ID 只执行和回复一次。占位后崩溃或回复结果未知时可能漏回复，避免自动重做副作用。去重记录持续保留 |
| 收发和故障处理 | 复用 message.go 的 DirectText 和 Reply，wx-chat 在 restoreWeixin 前设置 s.wx.handle，接收 WeixinInput 和原上下文回复函数。断网退避 1 至 30 秒。已绑定 expired 先 POST action=logout 再扫码 | 模拟断线恢复、context_token、收件人、正文、-14 失效及重启停用、注销取消在途长轮询并删除本地账号通过。注销为本站解绑。当前未接业务处理器时有效私聊保留游标并退避。二维码页面、配对和真实对话归 wx-chat |

Windows 离线 Go 缓存 bin/go-cache，临时目录 bin/tmp16c。go test ./internal/server/api ./internal/server/weixin -run 'TestAttachmentUploadAndMultimodalTurn/Weixin|TestDirectText' -count=2 通过。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 BitBlt、截屏 502 失败，见 bin/wx-all.log。仅排除这两项后通过，见 bin/wx-rest.log。go vet ./...、npm.cmd --prefix web run build、Node 四个测试文件 9/9、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入被拒。真实微信、手机扫码、外网、交互桌面、Linux 实机、PostgreSQL、多进程故障切换和真实断电均未验。

## 1.6-review · 2026-12-28

原有 1.6a–d 本地专项通过，全量测试有两项桌面环境失败。下方分项保留历史记录和详细验收步骤。cmd/server、cmd/agentd、Makefile、scripts/build.ps1、scripts/release.ps1、Web 包和锁文件、App.tsx 版本占位统一为 1.6.0。README.md 已补升级、操作及回退说明。沿用下方各项启动迁移，本轮只扩展任务 payload JSON。

| 项目 | 路径及复验 | 本轮证据 |
| --- | --- | --- |
| 1.6a | TaskCenter.tsx → api/tasks.go → store/tasks.go。提交并按状态过滤，检查日志、并发、暂停续跑、取消、失败重试及重启确认 | BackgroundTasks 验证两任务上限、同会话串行、检查点和中断禁止普通续跑。新增请求摘要，复用标识但修改步骤或可选标记返回 409。旧任务没有摘要，同会话沿用原去重行为 |
| 1.6b | Projects.tsx → store/project.go、agent/runner.go。克隆项目，检查模型、规则、Skills、记忆、环境名和工具目录，旧项目目录无效时尝试生成计划和入队 | Projects、TestProjectDirectory 通过。api/tasks.go 在入队前补查目录，新增持久化无效相对路径用例，两入口均返回 403。分支、技术栈及命令为项目配置，项目列表仍依赖最近 100 条会话 |
| 1.6c | TaskCenter.tsx、taskPlan.ts → api/tasks.go。生成计划，运行时调整、跳过、补充，然后重发最初请求 | BackgroundTasks 验证返回同一任务并保留修改后的四步计划，模型调用顺序、耗时和版本冲突通过。Node 验证重试计时与重连冻结 |
| 1.6d | Notifications.tsx、sw.js、TaskCenter.tsx → api/notifications.go。模拟六渠道完成、失败、审批、长任务及免打扰和去重，按链接 ID 查询 | TestNotificationDelivery、TestNoticeLimits、Notifications 和前端链接测试通过。BackgroundTasks 新增本人单条、他人空列表及指令脱敏断言。页面收到空列表后提示任务不存在或无权查看，浏览器显示待验 |

本地复验使用工作树 bin/go-cache、bin/tmp16c 和离线 Go 依赖。并行运行多条 Go 命令时包扫描遇到临时目录消失，以下全量和排除项结果均为串行复跑。

- `go test ./internal/server/api ./internal/store -run 'TestNotice|TestNotification|TestAttachmentUploadAndMultimodalTurn/(Projects|Notifications|BackgroundTasks)|TestProjectDirectory' -count=2` 通过。
- `node --test web/notifications.test.mjs web/stream.test.mjs web/taskPlan.test.mjs web/performance.test.mjs` 9/9 通过。npm.cmd --prefix web run build、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入被拒。
- go test ./... 仅 TestScreenCapturePrimary、TestEndToEndControlPlaneAndDaemon 在 Windows BitBlt 截屏及 HTTP 502 失败，见 bin/review16.log。仅排除这两项后通过，见 bin/review16-rest.log。
- 待验交互 Windows 桌面、手机锁屏与断网恢复、浏览器通知和登录跳转、真实模型及设备、PostgreSQL、Linux 实机和真实断电。仅按单服务实例验收，通知使用本地模拟。

## 1.6d 任务与审批通知 · 2026-12-28（本地模拟通过）

登录后进入控制台 → 任务 → 任务与审批通知。设置 PUBLIC_URL 为用户可访问的 HTTPS 站点根地址，保持服务端 SecretKey 稳定。internal/server/api/notifications.go 提供 GET/POST /api/v1/notifications，web/src/Notifications.tsx 支持逐项替换或移除。system_settings 按用户加密保存，密钥轮换前需迁移配置，否则原配置无法解密。启动时 internal/store/tasks.go 为 SQLite 和 PostgreSQL 增建 notification_claims 表，旧版回退可保留。版本号随 1.6 里程碑更新。

| 能力 | 操作与实现 | 本地验证和边界 |
| --- | --- | --- |
| Web Push | 点订阅本机并保存，允许浏览器通知。api/webpush.go 使用 VAPID、aes128gcm，web/public/sw.js 处理显示与点击 | TestNotificationDelivery 检查加密信封和认证头，web/notifications.test.mjs 验证同源点击及非法片段。每用户保存一个订阅，移除停止服务端投递。浏览器实收待验 |
| 企微 | 填群机器人完整 URL，发送 text.content | 本地 RoundTripper 验证目标和 errcode=0 |
| 飞书 | 填无签名自定义机器人 URL，发送 content.text | 同测 code=0，签名机器人未支持 |
| Telegram | 填 Bot Token、空格、Chat ID，通过 sendMessage 投递 | 同测 ok=true，TestNoticeLimits 验证业务拒绝 |
| Bark | 填 api.day.app 设备 Key，POST /push 携带 url | 同测 code=200 |
| Webhook | 填公网 HTTPS 443，接收 JSON 字段 Title、URL | 同测 2xx。连接时校验实际 IP，禁代理与重定向，TestNoticeLimits 覆盖回环、私网及非标准端口 |
| 完成、失败 | api/tasks.go 在保存终态后通知任务所有者。分别完成任务、触发模型失败，查看通用标题与详情链接 | TestNotificationDelivery 模拟两种事件，BackgroundTasks 覆盖队列。取消不触发失败 |
| 审批 | agent/runner.go 创建审批后通知请求人，链接进入 App.tsx 审批中心。按 ID 定位，store.go 保留设备授权过滤和原审批操作 | 模拟验证审批链接，真实设备审批与点击联调待验 |
| 长任务 | 设置 1–1440 分钟，默认 10。每步开始读取阈值，按累计执行时长计时 | 模拟已超时、取消。执行中改阈值于下一步生效 |
| 免打扰、去重 | 设置 Asia/Singapore 22:00 到 07:00，时段内丢弃。按用户、对象、事件和终态版本先占位，长任务每任务一次，记录保留一个月 | TestNoticeLimits 验证跨午夜边界，SQLite 重复事件仅投递一次。异步尽力发送，失败记日志，无自动补发 |
| 授权、脱敏 | TaskCenter.tsx 按链接 ID 查询本人任务，审批复用登录用户权限。链接仅带对象 ID。配置 GET 只返回渠道状态和公钥等公开设置 | attachment_test.go 的 Notifications 验证两用户隔离、私网拒绝、隐藏密钥和移除。真机登录跳转待验 |

go test ./internal/server/api -run 'TestNotice|TestNotification|TestAttachmentUploadAndMultimodalTurn/(Notifications|BackgroundTasks)' -count=2 通过。npm.cmd --prefix web run build、node --test web/notifications.test.mjs web/stream.test.mjs web/performance.test.mjs web/taskPlan.test.mjs（9 项）、go vet ./...、git diff --check 通过。GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入被拒。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 BitBlt 截屏失败和 HTTP 502 未通过，见 bin/test16d-all.log。仅排除这两项后通过，见 bin/test16d-rest.log。待验交互 Windows 桌面、PostgreSQL、Linux 实机和手机。全部渠道使用本地模拟，未向外部服务发消息。

## 1.5-review · 2026-12-28

以下为本轮复核结果，各小节保留原始验收步骤、条件和历史数据。服务端和执行端 main.Version、Makefile、scripts/build.ps1、scripts/release.ps1、Web 包及锁文件和上传版本占位值统一为 1.5.0。README 补充升级、回退及操作说明。沿用启动时的 messages.trace_json 增量迁移。

| 项目 | 本轮核对与修复 | 实测与边界 |
| --- | --- | --- |
| 1.5a | agent/stream.go 按非流 JSON 的每次读取进度重置空闲时限，拒绝流式非函数工具。 | TestNonStreamIdleProgress、TestStreamFragments、TestModelTimeouts、TestModelFallback 通过。附件集成覆盖停止、权限和部分文本。真实供应商待测。 |
| 1.5b | 核对 App.tsx 单次确认、server.go 备用配置匹配、recovery.go 尝试记录与退避、runner.go 续写工具限制。 | TestRecovery 和附件集成通过，含取消退避、熔断探测、缓存用量。手机确认和多实例待测。 |
| 1.5c | 复核 context.go 预算、摘要和成组裁剪，runner.go 记忆降级、依赖缓存和命令路径。 | TestContextPacking、TestContextBatch、TestContextIsolation 及本地 MCP 集成通过。外部记忆和真实设备并发待测。 |
| 1.5d | store/history.go 保留空正文用户消息。useHistory.ts 在历史返回前收到 tool_start 时按 ID 插入或更新。events.ts 保留最近有效游标。 | History 新增纯图片分页校验通过。stream.test.mjs 覆盖无 ID 事件后恢复，SSE 重放、拥塞测试通过。工具启动与分页交错、虚拟滚动待浏览器实测。 |
| 1.5e | 按下文 Performance 命令复跑，Windows 回环每项 20 次，见 bin/review15-perf.log。 | P95 毫秒为确认 1.033、准备 2.168、转发 0.527、全量 31.466、分页 3.022、快照 3.201、重放 1.504。Node 3.002 秒输入 193 次，刷新 32 次即 10.66 Hz。手机绘制、内网首屏、弱网恢复待测。 |

本轮 npm.cmd --prefix web run build、node --test web/stream.test.mjs web/performance.test.mjs（6 项）、node --check web/measure-paint.js、go vet ./...、git diff --check 通过。GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./... 退出 0，Go 提示用户目录模块版本缓存写入被拒绝。PostgreSQL、Linux 实机和反向代理待验。

go test ./... 退出 1，见 bin/review15.log。TestScreenCapturePrimary 在 BitBlt 失败，TestEndToEndControlPlaneAndDaemon 同一原因返回 HTTP 502，后续步骤未执行。仅排除这两项的 go test ./... -skip '^(TestScreenCapturePrimary|TestEndToEndControlPlaneAndDaemon)$' 退出 0，见 bin/review15-rest.log。需在可交互 Windows 桌面复测这两项。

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

## 1.5d 事件恢复和长会话 · 2026-12-28

| 能力 | 实现路径 | 验收步骤与本地证据 |
| --- | --- | --- |
| SSE ID 与重放 | internal/server/sse/broker.go、internal/server/api/history.go | 连接会话 events，保存首帧 ID，断开后发布事件，用 Last-Event-ID 重连。TestAttachmentUploadAndMultimodalTurn/HTTPReplay 通过，验证请求头优先于 after。TestReplay、TestUserReplay 验证会话隔离、用户隔离和不重复发送游标所在事件。 |
| 拥塞和快照 | broker.go、web/src/useHistory.ts、App.tsx、AlertsSettings.tsx | TestReplay 向慢订阅者连续发送 257 帧，验证收到带草稿的 snapshot 和后续 agent_done，过期游标重新同步时草稿已清空。通过。客户端收到 snapshot 后重新获取有权限的持久状态。全进程重放窗口最多 192 项、8 MiB 数据，每连接 256 帧，活跃回复草稿上限 1 MiB，终稿按 ID 覆盖。 |
| 离线、后台恢复和取消 | web/src/events.ts、useHistory.ts、VirtualList.tsx | 聊天、用户事件和告警共用连接逻辑，隐藏或离线时断开，恢复时携带 after，错误重试间隔 0.5 至 10 秒。切换会话或卸载时取消连接、计时器和相关历史请求，折叠输出取消下载。web/stream.test.mjs 模拟浏览器事件验证断网、切后台、游标、去重、关闭后不再接收，通过。整轮停止由附件集成测试覆盖。 |
| 历史游标 | internal/store/history.go、store.go、internal/server/api/history.go、web/src/api.ts | 会话顶部点「加载更早记录」，每页 50 条，服务端允许 1 至 100 条，按 created_at 和 ID 合并消息与调用。「回到最新」重新同步。TestAttachmentUploadAndMultimodalTurn/History 在 SQLite 验证相同时间戳跨页、错误游标和超限 400、越权 403，通过。未传分页参数沿用完整详情。 |
| 工具输出按需加载 | internal/store/models.go、history.go、web/src/VirtualList.tsx | 分页仅返回 output_pending，展开历史工具卡后按会话和调用 ID 取输出。History 验证首屏不含输出、按需读取原文、缺失 404、越权 403，通过。实时执行仍接收工具流和最终结果。 |
| 分片、增量更新和缓存 | web/src/stream.ts、useHistory.ts | 以消息或调用 ID 合并分片，75 毫秒刷新，终稿前立即刷新。消息和调用各保留最多 300 条，向前翻页淘汰较新条目，实时工具预览保留末尾 262144 个字符。前端测试覆盖分片顺序、取消、终稿去重、双向缓存淘汰，通过。 |
| 虚拟列表与滚动 | web/src/VirtualList.tsx、App.tsx | 视口上下预留 600px，离开范围后以实测高度占位。距底部 32px 内跟随，向上阅读时记录可见行及偏移。构建通过。待浏览器实测长会话翻页、展开工具、滚动时持续输出和图片延迟加载。 |
| 按职责拆分 | internal/server/api/history.go、internal/store/history.go、web/src/events.ts、useHistory.ts、VirtualList.tsx | 从 server.go、App.tsx 抽出历史查询、事件连接、会话同步与列表渲染。Go 编译、vet、TypeScript 和 Vite 构建通过。 |

### 本地验证和遗留

- Windows 工作树内使用 bin/go-cache 和 bin 临时目录，GOPROXY=off，测试进程 PATH 排除 WindowsApps。专项 go test ./internal/server/sse ./internal/server/api -run "Test(Replay|UserReplay|AttachmentUpload)" -count=2 通过。随后增加 HTTPReplay，在下述排除截屏的回归中通过。
- go test ./... 失败，bin/test15d.log 记录 TestScreenCapturePrimary 的 Windows BitBlt 失败及 TestEndToEndControlPlaneAndDaemon 截屏 HTTP 502。go test ./... -skip "^(TestScreenCapturePrimary|TestEndToEndControlPlaneAndDaemon)$" 通过。两项待交互桌面复验。
- npm.cmd --prefix web run build、node --test web/stream.test.mjs（5 项）、go vet ./...、git diff --check 通过。GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./... 退出码 0，Go 提示用户目录模块版本缓存写入拒绝访问。
- 沿用既有表及配置，无数据库迁移，版本元数据随 1.5 里程碑统一更新。重启或跨实例超出重放窗口时重新取持久状态，尚未落库的分片只在原进程保留。未实测 PostgreSQL、Linux 实机、多实例、反向代理、真实弱网及手机后台恢复。性能指标留待 1.5e 实测。

## 1.5e 可复现性能基准 · 2026-12-28

Windows amd64，Go 1.27.4，Node 24.19.0。internal/server/api/attachment_test.go 和 performance_test.go 复用鉴权 HTTP、实际 Coordinator、内存 SQLite、SSE 和回环模型。单会话串行 20 轮，沿用附件测试已有历史，模型解码请求后立即写首段，延迟 120 ms 结束。随后追加 2000 条每条 1020 字节的中文正文，串行测 20 组历史与恢复。每项按升序取第 10、19、20 个值，单位 ms。计时器报告的 0 表示低于可辨精度。同版本路径对照，未运行旧版本，未采集线上数据。

| 目标 | 本地验收路径与对照 | P50 / P95 / 最大值 | 状态 |
| --- | --- | --- | --- |
| 反馈 <100 ms | POST messages 到收到 202，整轮到 agent_done 对照为 122.254 / 122.848 / 123.375 | 0.524 / 1.033 / 1.057 | 接口通过，点击反馈待测 |
| 本地预处理 P95 <300 ms | 同一起点到本地模型写首段前，含回环传输和请求解码，外部依赖无等待 | 2.058 / 2.582 / 2.598 | 通过，长历史追加前测量 |
| 首段转发 <100 ms | 模型写入前到客户端读到含首段正文的 assistant_delta | 0 / 0.512 / 0.517 | 通过 |
| 长会话内网首屏 <1 s | 全量 GET 并解码 20.158 / 32.510 / 51.661，limit=50 为 2.506 / 3.044 / 3.085，检查最新 ID。右栏含建立 SSE 和快照 | 3.031 / 3.545 / 4.034 | 回环通过，内网绘制待测 |
| 重连恢复 <3 s | 断开后发布事件，带有效游标重新请求到收到新 ID 和数据。失效游标走上一行快照恢复 | 0 / 1.503 / 1.504 | 回环通过，浏览器退避与弱网待测 |
| 输出 10–20 Hz | web/performance.test.mjs 调用 src/stream.ts 的 batchChunks，每次请求等待 5 ms。单次 3.010 s 实际 195 次输入，逐片更新对应 64.78 Hz，合并后 32 次，末次手动刷新另计并核对全文 | 10.63 Hz，首次回调 85.79 ms | Node 通过，屏幕帧率待测 |

在工作树根目录用 PowerShell 运行，性能阈值测试单独执行以降低负载干扰。Go 基准超限会失败，快照恢复按更严格的首屏阈值验收。

~~~powershell
$env:REMOTE_AGENT_PERF15 = '1'
go test ./internal/server/api -run 'TestAttachmentUploadAndMultimodalTurn/Performance' -count=1 -v
Remove-Item Env:REMOTE_AGENT_PERF15
node --test web/stream.test.mjs web/performance.test.mjs
~~~

浏览器复测入口为 web/measure-paint.js，在隔离的测试页面 DevTools Snippets 运行。保持前台，用有效输入点击发送，记录提交至按钮禁用或停止按钮出现后的双动画帧。切换到末条可见正文含 PERF-LAST 的 2000 条测试会话，记录点击到标记进入视口。将该标签离线，在另一测试客户端追加含 PERF-REPLAY 的消息，再上线，记录 online 到新标记进入视口。每组使用新的测试会话，重复 20 次，记录设备、浏览器、网络延迟、最大值及超时。双帧为绘制近似，实际帧用 Performance 时间线核对。调用 window.stopAgentPaintProbe() 结束。脚本仅完成 node --check，未实测手机、内网、代理、真实模型、PostgreSQL 和 Linux 实机。

本地使用 bin/go-cache 和 bin 临时目录、GOPROXY=off、进程 PATH 排除 WindowsApps。专项通过，前端 6 项通过，npm.cmd --prefix web run build、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入提示拒绝访问。go test ./... 失败，bin/test15e.log 中 TestScreenCapturePrimary 报 BitBlt 失败，TestEndToEndControlPlaneAndDaemon 截屏 HTTP 502，待交互桌面复测。仅排除上述两项后回归通过，见 bin/test15e-rest.log。基准无需数据库迁移，版本元数据随 1.5 里程碑统一更新。

## 1.6a 持久后台任务中心 · 2026-12-28

本地专项通过，外部环境待验。版本元数据随 1.6 里程碑统一更新。internal/store/store.go、tasks.go 在启动时为 SQLite 和 PostgreSQL 增建 background_tasks 及状态、用户索引。旧版本回退前先停止或清空排队任务，保留表供升级恢复。按单控制服务实例运行。

| 能力 | 实现与复验 | 本地证据 |
|---|---|---|
| 提交、持久化、过滤与日志 | web/src/App.tsx、TaskCenter.tsx、api.ts、styles.css → internal/server/api/server.go、tasks.go 的 GET/POST /api/v1/tasks。本人会话点任务，每行一条主模型指令，最多 20 步、请求体 32 KiB。切换状态，重开查看最近 100 条及每项最近 100 条 UTC 日志。详情输出见会话 | HTTP 重复提交返回同一 ID，状态筛选、非法参数、跨用户提交与控制、过期版本冲突通过。列表省略指令及模型配置 |
| 排队、限流、锁屏继续 | 服务端独立上下文，每步复核用户、会话、设备操作权限及模型地址和名称，复用 internal/server/agent/runner.go 及原审批、审计。三会话同时提交，锁屏再打开查看进度 | 本地 HTTP 请求结束后仍执行，三会话仅两个进入阻塞模型，同会话串行。实际手机锁屏待验，服务和设备需在线，审批仍需人工处理 |
| 暂停、继续、取消、重试 | 首步执行中暂停，完成后从下一步继续。取消排队任务或向运行轮次发停止信号。失败先核查工具记录再手动重试当前步 | SQLite + 本地 HTTP 模型验证暂停检查点、续跑、排队与运行取消、模型缺失失败及重试保留进度 |
| 重启与未知副作用 | 调用前持久化运行态，成功后写完成步数。服务重启扫描队列，运行、暂停中、取消中转待确认。核对会话后选择确认重跑或取消 | 同库重新构造 API 服务，验证排队恢复、中断拒绝普通继续、显式确认后跳过已完成步。未做真实断电、多实例验证 |

专项 go test ./internal/server/api -run TestAttachmentUploadAndMultimodalTurn/BackgroundTasks -count=2 通过，见 internal/server/api/attachment_test.go。npm.cmd --prefix web run build、node --test web/stream.test.mjs web/performance.test.mjs（既有 6 项）、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入提示拒绝访问。go test ./... 在 TestScreenCapturePrimary、TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 截屏失败及 HTTP 502 未通过（bin/test16a.log），仅排除这两项后通过（bin/test16a-rest.log）。未实测交互桌面、手机浏览器操作与断网、真实模型和设备、PostgreSQL、Linux 实机。

## 1.6b 项目工作区 · 2026-12-28

本地专项通过，实机待验。internal/store/store.go、models.go、project.go 在 SQLite 与 PostgreSQL 启动迁移中给 chat_sessions 增加 project_json TEXT，默认 JSON null 兼容普通会话。项目配置为会话快照，同项目新会话复制配置与项目 ID。回退保留列，旧服务无法应用项目约束，回退前停止项目任务与会话。版本元数据随 1.6 里程碑更新。

| 能力 | 入口、实现与复验 | 证据与边界 |
|---|---|---|
| 设备授权与环境 | web/src/Projects.tsx、api.ts、types.ts → internal/server/api/server.go 的 POST /api/v1/sessions。控制台点项目，选设备授权范围内的绝对目录，环境填 TOKEN,HOME。尝试越界目录、赋值及其他用户的来源会话 | internal/store/project_test.go 验证 Windows 盘符、同前缀越界、父目录、Linux 授权与撤销。internal/server/api/attachment_test.go 验证赋值 400、跨用户复制 403。配置限 16 KiB，环境仅保存名称 |
| 分支、技术栈、构建、测试、常用命令 | 在新建项目填写预期 Git 分支、技术栈及命令。打开项目详情，点击命令填入直连工具，核对后执行。分支由用户指定，实际分支可通过 git branch --show-current 核实 | web/src/App.tsx、Projects.tsx、styles.css 构建通过。命令点击、实际仓库和手机布局待验 |
| 模型、规则、Skills、记忆与会话 | 同设备创建 A、B，分别填模型及独立指令和手工记忆，切换项目后新建对话。internal/server/agent/runner.go 使用项目配置并关闭全局记忆召回和保存，api/tasks.go 复用项目模型 | SQLite + HTTP 模型验证不同项目 ID、同项目复制、请求指定无效模型仍走项目模型，提示包含 A 的规则、Skills、记忆、环境名且无 B 记忆。当前项目入口依赖最近 100 条会话，删除最后一个会话也会删除该项目配置。配置变更需新建项目 |
| 工具 cwd | 直连与 AI 共用 ExecuteToolWithID，审批哈希前绑定 shell cwd、文件与搜索路径。用 pwd 或 Get-Location 核对 | 单测验证覆盖外部 cwd、相对文件路径与搜索默认目录，HTTP 越界读取 400。命令内部访问范围仍由设备策略、审批和操作系统权限决定，真实设备执行待验 |

专项 go test ./internal/server/api ./internal/store -run 'TestAttachmentUploadAndMultimodalTurn/Projects|TestProjectDirectory' -count=2 通过。npm.cmd --prefix web run build、node --test web/stream.test.mjs web/performance.test.mjs（既有 6 项）、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入提示拒绝访问。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 截屏失败及 HTTP 502 未通过，见 bin/test16b-final.log。排除这两项后通过，见 bin/test16b-rest.log。交互桌面、真实模型、PostgreSQL 和 Linux 实机待验。


## 1.6c AI 计划与执行中调整（本地专项通过）

| 能力 | 实现与验收 | 证据与限制 |
| --- | --- | --- |
| AI 计划 | web/src/TaskCenter.tsx 输入目标，点 AI 生成计划，检查并编辑文字、标记可选或移除可选项，再加入队列。internal/server/agent/plan.go 使用当前或项目模型，仅发送目标，无工具 | internal/server/api/attachment_test.go 的 BackgroundTasks 用 HTTP 模型生成草案，跨用户请求 403。草案只在页面内保存，切换会话或模型清空 |
| 步骤耗时进度 | internal/store/tasks.go 在现有 JSON 保存步骤状态和毫秒数，旧任务缺省为必选。任务列表每两秒刷新，查看步骤内容需重新授权。web/src/taskPlan.ts 展示累计执行耗时 | SQLite 回读验证耗时和跳过状态，Node 验证重试累加和中断冻结。异常中断未结算的时间、历史旧步骤耗时无法还原。完成进度含跳过项 |
| 调整和跳过 | internal/server/api/tasks.go 在排队、运行或暂停时查看步骤内容，调整未开始步骤，跳过可选项。版本冲突后刷新 | HTTP 验证当前步修改和必选跳过返回 409，跨用户查看与调整返回 404，检查实际模型调用和更新后详情 |
| 补充指令 | 在运行中点补充指令，当前步结束后按提交顺序独立执行，暂停时等继续。每个任务含补充最多 20 步 | 阻塞模型验证补充先于修改后步骤，跳过项无调用，旧版本重复提交 409。沿用任务权限、审批与中断确认 |

专项 go test ./internal/server/api -run TestAttachmentUploadAndMultimodalTurn/BackgroundTasks -count=2、npm.cmd --prefix web run build、node --test web/taskPlan.test.mjs web/stream.test.mjs web/performance.test.mjs（8 项）、go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入被拒。Go 缓存及临时目录使用 bin/go-cache 和 bin/tmp16c，测试进程 PATH 排除不可访问的 WindowsApps。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 BitBlt 与截屏 502 失败（bin/test16c-all.log）。排除上述两项的结果见 bin/test16c-rest.log。交互桌面、手机浏览器、真实模型、PostgreSQL 和 Linux 实机待验。沿用现有表，无 DDL，版本号留至 1.6 里程碑。

## 1.7agents 设备 Agent 中心 · 2026-12-28

| 验收项 | 实现与操作 | 本地证据 |
| --- | --- | --- |
| 所有者授权 | 设备管理 → 策略与共享 → 启用 Agent 中心 → 保存。旧策略缺省关闭。proto/protocol.go 复用设备策略 JSON，无 DDL。internal/server/api/server.go 限定启用人和授权 ID，设备端 executor.Run 比对策略所有者与请求者 | TestAgentCenter 在 SQLite、HTTP、WS、Windows 执行端验证默认关闭、共享操作者 403、错误请求人本地拒绝、撤权 403、拒绝携带路径。完全控制下仍检查授权 |
| 六卡片与刷新 | 展开该设备的 Agent 中心，刷新 Pi、Codex、Claude Code、OpenCode、Antigravity CLI、Valimart Harness。web/src/AgentCenter.tsx 采用自适应网格，按设备、所有者、版本及可用状态隔离组件内存，取消请求或失效后清理。登录显示未知，读取与写入当前未开放，分别由 history、chat、connect 单元接入 | web/inventoryState.test.mjs 验证切设备、撤权、暂停、旧端、离线。TestAgentCenter 连续刷新两次、断开返回 409、重连恢复。旧端能力缺失分支仅前端自动验证 |
| 可信探测 | internal/agent/localagents/probe.go 复用 Catalog。固定位置及白名单 PATH，拒绝软链和相对路径。桌面标记独立检测，CLI 固定 --version，隔离临时 HOME 和工作目录，输出限长、单次 3 秒，只回传数字版本。支持指定 npm JS 入口，跳过通用命令包装脚本 | TestProbeLayouts 用临时目录模拟两系统六家布局、Valimart 旧版与 5 版、桌面独装、npm 入口、项目 PATH、取消和响应校验。TestAgentCenter 编译并启动假 codex.exe，确认版本和输出过滤 |
| API、审批和审计 | POST /api/v1/devices/{id}/agents/probe 无请求体。internal/server/api/agent_center.go 校验在线能力与返回时授权。internal/server/agent/runner.go 复用审批、超时、取消、工具审计。agents.probe 排除在通用工具列表外，探测结果只走瞬时 RawOutput | TestAgentCenter 验证关闭自动读审批后需审批、通用工具校验拒绝、两次成功审计仅保留摘要。未做人工审批点击实测 |

前端 npm.cmd --prefix web run build、五个 web/*.test.mjs 共 10 项通过。go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 截屏失败及其 HTTP 502 未通过，见 bin/agents-tests.log。版本元数据留至里程碑。

外部待验包括 Windows/Linux 六家真实安装、不同发行渠道及重定向用户目录、Linux 实机权限、手机浏览器、交互桌面、PostgreSQL。检测局限于已知安装位置，纯软链、非标准目录或缺少受信 Node 的安装可能无法确认就绪。未安装或运行真实 Agent，未读取真实会话和登录文件。

仅排除上述两项后 go test ./... 通过，见 bin/agents-rest.log。go vet ./...、git diff --check 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块版本缓存写入提示拒绝访问。


## 1.7history 本地 Agent 历史 · 2026-12-28（本地专项通过）

| 能力 | 实现与验收 | 证据与边界 |
| --- | --- | --- |
| 设备与授权项目 | 设备本人启用 Agent 中心，在设备详情选择卡片 → 历史会话，选择授权目录或填写绝对子目录。internal/server/api/agent_history.go 的 POST /api/v1/devices/{id}/agents/history 经 runner、WS、executor 复核设备、所有者及目录。agents.history 使用读取审批，审计仅留调用参数和结果摘要 | TestAgentCenter 本地 HTTP、WS、SQLite 覆盖共享操作者 403、越界 400、离线 409、重连及撤权、审计无正文。TestHistory 覆盖跨设备 ID、混合项目、路径穿越、取消，软链断言仅在能创建软链时执行 |
| Pi、Claude Code、Codex | internal/agent/localagents/history_json.go 逐行读取固定目录，含 archived_sessions。查看摘要后打开详情，核对用户和助手文本，检查超长行提示 | TestHistory 三套 JSONL 临时 HOME 夹具含超长行、推理过滤和文本脱敏。单行上限 1 MiB，每目录扫描最多 2 万项。无法验证目录、跨目录或缺少标识的记录跳过 |
| OpenCode、Valimart Harness | history_sql.go 使用只读 SQLite、查询事务和 1200ms 忙超时，按 session 或 session_v2 选结构。Valimart 同时读取 opencode.db 和 opencode-local.db，库名参与会话标识 | TestHistory 验证标准三表、新版三表、双库同 ID、跨会话 part 和工具过滤。更多厂商结构变体待实机确认 |
| Antigravity CLI | conversation_summaries.db 逐项核验 workspace_uris，详情仅展示官方摘要 | TestHistory 验证含越界工作区的摘要被过滤、无推测正文 |
| 浏览与管理 | web/src/AgentHistory.tsx 按时间和置顶排序，搜索标题、别名、目录或摘要，筛选归档状态。选择详情后置顶、重命名或归档，再查询核对。标记写入现有 system_settings，按用户、设备、Agent、会话隔离，无 DDL，厂商数据只读 | TestAgentCenter 验证 21 条消息分两页、标记重复保存、归档和别名检索。列表和详情每页 20 条，单条文本截至约 16 KiB。每请求最多汇总 1000 个会话，SQLite 每库先取最新 1000 条，达到上限有提示。规则脱敏无法识别所有自然语言中的秘密 |

npm.cmd --prefix web run build、node --test web/*.test.mjs（10 项，含授权目录和能力变化清理状态）、go vet ./... 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录模块缓存写入提示拒绝访问。go test ./... 仅 TestScreenCapturePrimary 与 TestEndToEndControlPlaneAndDaemon 因 Windows BitBlt 截屏失败和 HTTP 502 失败，见 bin/history-all.log。仅排除这两项后通过，见 bin/history-rest.log。版本号沿用当前里程碑。真实六家安装和历史、Linux 实机、手机浏览器、交互桌面、PostgreSQL、超大历史性能及手工审批待验。


## 1.7install 六种 Agent 安装与升级 · 2026-12-28

| 验收项 | 实现与操作 | 验证和边界 |
| --- | --- | --- |
| 六卡片预览 | web/src/AgentCenter.tsx、AgentInstall.tsx。设备所有者启用 Agent 中心，展开安装 / 升级 → 预览安装包，检查平台、固定版本、SHA256、渠道和登录指引 | TestSignedInstall 六种临时目录夹具。所有渠道默认待配置，旧端提示更新，缺少签名或公钥无法安装 |
| 来源及依赖 | internal/agent/localagents/install.go 校验 Ed25519、提供商、系统和 CPU、PE/ELF 头、文件类型、1 GiB 上限及 SHA256。本机批准后隔离目录运行 --version 检查启动依赖，单次 3 秒 | 假执行器覆盖篡改、签名缺失、错误版本、清单变化。仅支持 amd64/arm64 独立原生 CLI。运行时依赖通过启动复检，未逐库枚举 |
| 授权与审计 | internal/server/api/agent_install.go 的 POST /api/v1/devices/{id}/agents/install 经 runner、guard、wsclient、executor。预览走读审批，安装走高风险审批且强制本机确认，Windows 托盘或 Linux 图形会话 /usr/bin/zenity。审核版本与散列后同意。无可用确认界面则拒绝 | TestAgentCenter 本地 HTTP、SQLite、WS、Windows 假 Codex 验证共享用户 403、URL 400、完全控制本机拒绝、预览、安装、复检和重连。审计记录固定状态，进度只传阶段 |
| 进度、取消与恢复 | installStream.ts 增量解析 NDJSON。可取消，设备执行最多 2 分钟，浏览器 3 分钟，另受策略时限约束。失败或断线后重新检查再确认。按 Agent 互斥，版本目录暂存后重命名，最终复检失败退回，probe.go 和对话优先使用签名有效的最高托管版本 | web/install.test.mjs 验证分片、日志过滤、断线。TestSignedInstall 验证重入拒绝、取消、幂等、失败后重试、升级保留旧版本。取消后用重新检查确认最终状态 |

管理员核实官方来源、版本和发行签名后预置独立文件。给 agentd 进程配置 REMOTE_AGENT_INSTALL_PUBLIC_KEY 为 Ed25519 公钥的 64 位十六进制字符串。以执行端用户主目录为基准，在 `.remote-agent/packages/<provider>/` 放置下表文件及 release.json、release.sig。JSON 字段 Provider 使用下表 ID，Platform 取 windows/amd64、windows/arm64、linux/amd64 或 linux/arm64，Version 为三段数字，SHA256 为二进制文件的 64 位小写十六进制摘要。release.sig 为管理员对 JSON 原始字节的 Ed25519 签名（64 字节二进制）。安装到同目录 `installed/<Version>/`，保留公钥以供后续核验。Linux 文件和父目录需禁止组及其他用户写入。登录时在本机使用该目录下的 CLI。

| Agent | provider | Windows / Linux 文件 | 当前渠道 |
| --- | --- | --- | --- |
| Pi | pi | pi.exe / pi | 待提供签名独立包，npm 多文件分发未覆盖 |
| Codex | codex | codex.exe / codex | 待配置，Windows 假包链路通过 |
| Claude Code | claude | claude.exe / claude | 待配置 |
| OpenCode | opencode | opencode.exe / opencode | 待配置 |
| Antigravity CLI | antigravity | agy.exe / agy | 待配置 |
| Valimart | valimart | valimart.exe / valimart | 待企业管理员核验并签名独立包 |

本地 npm.cmd --prefix web run build、node --test web/*.test.mjs（12 项）、go vet ./... 通过。Linux amd64 CGO_ENABLED=0 go build ./... 退出 0，用户目录 Go 版本缓存写入被拒。go test ./... 仅 TestScreenCapturePrimary 与 TestEndToEndControlPlaneAndDaemon 因 BitBlt 截屏及 HTTP 502 失败（bin/install-all.log）。仅排除这两项后通过（bin/install-rest.log）。沿用现有策略与审计表，无 DDL，版本元数据留至里程碑。六家真实发行物、真实登录、手机浏览器、Windows 托盘、Linux 桌面、ARM64、PostgreSQL 待验。未内置未经验证的官方版本或下载地址。

## 1.7a 授权交互终端 · 2026-12-28

| 条目 | 实现与验收 | 本地证据及边界 |
| --- | --- | --- |
| 所有者授权、策略审计 | 设备设置 → 允许本人申请交互终端，默认关闭。仅支持已授权全目录且开启完全控制的设备。internal/server/api/server.go、internal/store/store.go、proto/protocol.go 保存 terminal_owner。收紧目录或关闭全控清除授权。审计筛选 terminal.policy | TestTerminalPolicyAudit 使用 SQLite 和 HTTP 处理器，覆盖旧配置、管理员代授权拒绝、受限路径、重复保存、策略与目录并发冲突、审计失败回滚。无新表，旧策略缺字段时禁用。沿用当前 1.6.0 版本号，里程碑再更新 |
| 本机确认、过期、撤销、急停 | cmd/agentd/main.go、internal/agent/wsclient/terminal*.go 要求启动时和当前目录均无限制、全控、所有者匹配。每次新建仍需本机确认，Windows 托盘或 Linux 图形会话 /usr/bin/zenity。远程键鼠授权有效时拒绝申请。最长 5 分钟，另受命令时限限制。暂停、策略变更、设备撤销、守护进程掉线均终止授权 | TestTerminalGrant、TestTerminalEmergencyStop 验证过期、迟到确认、急停及旧进程隔离。TestTerminalDaemon 模拟本机拒绝后允许，再撤销并验证拒绝续连。已启动的独立外部服务不保证随终端退出 |
| 独立 WS、鉴权、会话审计 | GET /api/v1/devices/{id}/terminal，internal/server/api/terminal.go、internal/server/hub/terminal.go、proto/terminal.go。浏览器同源 Cookie、所有者和策略复核，绑定当前设备连接，设备侧复用已认证通道。每秒及输入输出时复查登录。审计筛选 terminal.session，记录操作与会话 ID，不记录输入输出 | TestTerminalWebSocket 用本地 SQLite、HTTP 和 WS 模拟执行端，覆盖跨站、非所有者、登录过期、游标、数据转发及审计脱敏。TestTerminalDaemon 使用真实 wsclient、Hub、Windows 原生控制台，设备注册使用本地夹具，未连接生产环境 |
| xterm.js、多标签、resize、Ctrl+C、手机快捷键 | web/src/App.tsx、TerminalPanel.tsx、terminalWire.ts、terminal.css，锁定 @xterm/xterm 5.5.0，从已有缓存离线安装。非受限会话 → 申请交互终端 → 新建，最多四标签。旋转屏幕触发 resize，快捷键含 Ctrl+C、Tab、Esc、方向键和回车。收起保留连接，关闭标签请求撤销 | TestTerminalNativeConsole、TestTerminalLocalProcess 实测 Windows ConPTY 创建、调整尺寸、命令回显、撤销释放，系统 cmd.exe 使用 Job Object。Linux /dev/ptmx 和 /bin/sh 仅交叉编译。web/terminalWire.test.mjs 验证快捷键字节、尺寸及同源地址。Ctrl+C 已测发送，实际长任务中断效果待验 |
| 重连、有界回放、人工接管 | 浏览器断开后按序号重连，最多 6 次退避，不重放输入。设备每会话保留 64 帧，每帧最多 4096 字节，缺口提示，撤销释放。另一同所有者页面 → 人工接管 → 选择在线会话，旧控制端失效。设备离线后须重新申请 | TestTerminalReplayTakeover 覆盖溢出、旧连接、重复授权和跨用户拒绝。TestTerminalDaemon 实测接管列表鉴权、接管、断开后重连、连续执行两次回显并检查序号、撤销及拒绝复用。web/terminalWire.test.mjs 测去重和缺口 |
| 选中输出交给 AI | 桌面选择 xterm 文字，手机用「长按选取」选择最近 100 行，加入草稿后人工检查发送。直连 shell.exec 的当前与历史输出也支持。web/src/terminalSelection.ts 限 4096 字，按行识别常见密钥、过滤控制字符 | web/terminal.test.mjs 覆盖同名选区、部分密钥、跨行、越界和私钥头。未知格式、跨屏或分行的秘密可能漏检。未向真实模型发送 |

外部待验包括 Linux PTY 实机与子进程清理、Windows 托盘与 Linux 桌面确认、手机浏览器软键盘及选区、跨网络代理、PostgreSQL 和真实模型。受限设备、旧执行端和无确认能力的环境不得使用原始终端。断网时页面无法保证即时撤销，请在设备端急停。

本地验证使用工作树 bin/go-cache 与 bin/tmp16c，测试进程 PATH 排除不可访问的 WindowsApps。go test ./internal/server/api ./internal/agent/wsclient -run Terminal -count=3 通过（bin/term-repeat4.log）。npm.cmd --prefix web run build、node --test web/*.test.mjs（17/17）、go vet ./...、git diff --check 通过。Linux amd64、CGO_ENABLED=0 的 go build ./... 和 API 测试包交叉编译退出 0，用户目录 Go 模块版本缓存提示拒写。完整 go test ./... 在 TestScreenCapturePrimary 与 TestEndToEndControlPlaneAndDaemon 两项因 BitBlt 截屏失败及关联 HTTP 502 未通过（bin/terminal-final.log），只排除这两项复跑通过（bin/terminal-rest.log）。未更改两项原测试。

## 1.7b 授权项目文件与变更 · 2026-12-28

| 验收项 | 实现与操作 | 本地证据与边界 |
| --- | --- | --- |
| 项目授权、审批、审计 | web/src/App.tsx、ProjectFiles.tsx → 项目会话 → 项目文件 · 搜索与变更。经 sessions/{id}/tool-run、internal/server/api/server.go、agent/runner.go、proto、wsclient 与 guard 复核操作权限、项目归属及设备目录。新变更工具按高风险审批，沿用完全控制策略。新工具审计仅记录路径、操作、记录 ID 和结果摘要 | TestV14FeaturesEndToEnd/ProjectHTTP 在本地 SQLite 建立项目会话，HTTP 与真实 WS 执行端验证查看者被拒、越界、保存、409 冲突和历史返回。夹具使用全控，人工审批流程待实机验收 |
| 文件树、搜索、编辑 | internal/agent/executor/project.go。点根目录、子目录和上一级逐层浏览，搜索区分大小写的字面文本，点命中打开。输入相对路径可在已有目录新建文件。编辑后快照并保存 | TestProjectJournal 使用临时非 Git 目录验证列表、搜索、新建和重复版本拒绝。搜索前 100 条，跳过敏感路径、常见依赖目录、二进制及超过 2 MiB 的文件。编辑器限 256 KiB UTF-8，目录默认 300 条 |
| 修改前快照、跨会话 | cmd/agentd/main.go、executor.go 和 project.go。项目编辑器、项目 fs.write、fs.edit、fs.write_base64 和普通文件 fs.remove 执行前持久化。切换同一项目另一会话，刷新历史，按来源会话及时间核对 | TestProjectJournal 重建执行器、更换会话后读取历史，另一用户无法撤销。按设备、用户、项目和根目录隔离，配置文件旁 .history 目录，AES-GCM 加密，重新配对更换令牌后旧历史无法解密。最多 100 条，原始内容约 22 MiB，优先淘汰已处理项。中断后状态未知的记录需人工核对磁盘再确认。无数据库迁移，旧执行端需升级，版本号随里程碑统一更新 |
| 任务及单文件 Diff、保留、撤销 | internal/server/api/tasks.go、agent/runner.go 传递后台任务 ID。web/src/projectHistory.ts、ProjectFiles.tsx 按任务分组，点击组或单条查看 Diff、保留或撤销。任务按倒序逐条执行，失败停止，刷新查看部分结果。保留仅标记决定。撤销新建文件会删除该文件 | TestProjectJournal 验证文本 Diff、保留、撤销、重复拒绝、取消、后续修改冲突。web/projectHistory.test.mjs 覆盖同文件多次变更、已处理跳过和冲突停止。Diff 预览最多 2000 行、约 300 KB，二进制仅显示摘要。任务操作不具备跨文件事务性 |
| 冲突与范围 | 打开后从另一窗口修改文件，再保存旧版本或撤销旧记录，检查内容未覆盖。使用 SHA-256 核对当前内容，缺失与空文件分开处理 | 本地执行器串行化写入，外部进程在最后一次校验与替换之间仍有竞争窗口。历史仅跟踪上述项目文件工具，不覆盖任意 Shell、外部程序、目录树或重命名。恢复文件内容不恢复 ACL、时间戳等元数据。项目普通文件快照上限 2 MiB |

本地验证通过 TestProjectJournal 和 TestV14FeaturesEndToEnd/ProjectHTTP（bin/p17target.log）、npm.cmd --prefix web run build、node --test web/*.test.mjs（18/18）、go vet ./...、git diff --check。Linux amd64 CGO_ENABLED=0 的 go build ./... 退出 0，用户目录模块版本缓存提示拒写。完整 go test ./... 仅 TestScreenCapturePrimary 和 TestEndToEndControlPlaneAndDaemon 失败，分别为 Windows BitBlt 截屏失败及关联 HTTP 502（bin/p17final.log）。手机浏览器布局、真实审批、真实模型后台任务、Linux 设备运行、PostgreSQL、进程崩溃与断网实机恢复待验。未部署或发布。

### Windows 交互桌面对照（Remote Agent 外层，2026-12-28T12:36:32）
同一工作树在 Codex 沙箱外运行 go test -count=3 ./internal/agent/executor ./internal/server/api -run '^(TestScreenCapturePrimary|TestEndToEndControlPlaneAndDaemon)$' 退出码 0，未跳过截屏，相关 tracked diff 指纹 d5bc74c5d43f25ec461bc44356ef8a21da2af6b7。仅本机环境对照，不代表其他平台验收。
ok  	github.com/ethanfly/remote-agent/internal/agent/executor	0.218s
ok  	github.com/ethanfly/remote-agent/internal/server/api	2.489s

### 2026-12-28 Windows 本机最终复验（非沙箱）
第三轮审查结束后重新运行 TestDesktopGDIOnePixel、TestScreenCapturePrimary、TestEndToEndControlPlaneAndDaemon，各3次通过，含 ScreenCapture 子测试。Go 全量 -count=1、go vet ./...、Linux amd64 CGO_ENABLED=0 go build ./...、前端生产构建及 Node 34/34、git diff --check eb14d8d 通过。外部厂商、设备及线上环境验收仍未完成。
