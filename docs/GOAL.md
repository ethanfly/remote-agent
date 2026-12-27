# Remote Agent 1.5–1.8 交付目标
从 v1.4.0 eb14d8d 开始按下列编号完整实现，面向真实用户，不接受空按钮、仅文档、伪测试、伪数据或只有 API 无入口。中文、手机优先，兼容旧客户端、既有会话和配置。每项要在 docs/DELIVERY.md 单列状态、实现路径、验收步骤、自动验证结果和未验证环境。按里程碑更新版本元数据、迁移和使用说明，不发布。
## 1.5 性能与可靠性
1.5a OpenAI 兼容真流式增量、分片工具参数拼接完成再执行、非流兼容、半途失败保留部分文本；连接/首响应/流空闲/总时限分别可配，默认建议10/180/90/600秒；超时/视觉/限流等准确分类；整轮停止贯穿前后端。
1.5b 请求ID、分阶段耗时/首字/用量/缓存命中可视化；指数退避和上限、健康探测熔断、用户显式授权的备用模型与手动继续；断点保留结果，绝不重复副作用，不向未授权供应商转数据。
1.5c 模型预算、历史摘要压缩、工具结果裁剪去重且成组、原件可查，上下文计量及 /context /compact /clear；记忆与独立准备并行，记忆1.5秒降级、连续3次失败熔断60s；隔离缓存、MCP 5分钟和Skills配置失效，依赖状态提示；无依赖只读工具限并发4，副作用串行。
1.5d SSE事件ID、重放和快照兜底，拥塞不丢关键状态、断网/后台恢复去重；历史游标分页含工具输出按需加载、虚拟列表、分片50-100ms合并、有界缓存、按ID增量更新、不抢滚动；统一连接状态和取消，按职责拆分前后端大文件。
1.5e 可复现基准与实测：反馈<100ms，本地预处理P95<300ms(不含外部等待)，首段转发<100ms，长会话内网首屏<1s，重连恢复<3s，输出10-20Hz；记录条件/样本/前后数据，不把模拟当线上。
## 1.6 任务工作台
1.6a 持久化后台任务中心，排队、并发限制、状态过滤、进度日志、暂停继续取消、失败重试、重启恢复和检查点，未知副作用等待确认，不自动重放；锁屏后继续。
1.6b 项目工作区：设备授权目录、Git分支、技术栈、构建测试/常用命令、模型、规则、Skills、记忆和会话按项目隔离，环境只引用，工具使用项目cwd。
1.6c AI计划步骤及耗时进度、调整/跳过可选项、执行中补充指令安全节点生效。
1.6d Web Push、企微、飞书、Telegram、Bark、Webhook真适配和配置；完成失败审批长任务通知、免打扰、去重、授权详情链接。测试用本地mock，不发真实消息。
## 1.7 开发工作台
1.7a xterm.js + Windows ConPTY / Linux PTY 交互终端，授权独立WS、多标签、resize、Ctrl+C、断线重连和有界回放、手机快捷键、人工接管与选中输出交给AI分析。仅显式授权会话，审计、过期撤销、急停，不可绕过审批或目录限制，受限环境无法保证时禁用原始终端。
1.7b 文件树、项目搜索、编辑器、修改前快照含非Git、任务和单文件Diff/保留/撤销、冲突保护、跨会话历史。
1.7c Git状态/分支切换创建/历史/Diff/AI Review和提交说明/冲突分析/提交推送显式确认/Worktree管理。只用临时测试仓库及本地假远端验证。
1.7d 优化已有授权屏幕预览：自适应尺寸质量、变化区域更新、后台暂停/单飞、移动事件节流、显式授权文本剪贴板、拖放传输、手机缩放触控板、高清模式、延迟帧率流量。WebRTC仅后续探索不要求重写。
## 1.8 自动化与运维
1.8a 用户可管理定时任务，时区、错过处理、防重复、停启、运行历史、自然语言生成待确认草案；普通脚本和AI分开，可复用多步骤工作流，依赖/失败策略、多设备协同和权限复核。
1.8b 授权服务健康巡检，异常时才AI分析，恢复通知，定期生成工作报告，沿用通知设置。
1.8c 模型监控面板：按用户/模型/时间聚合首字、成功/超时率、阶段耗时、Token/缓存/可配置价格成本，未知用量明确标注；最终全链路回归、迁移升级与回退文档。
## 全程约束
每项既有RBAC/审批/审计/本地策略不降级，租户隔离、输入限制、密钥脱敏、出站网络防SSRF；SQLite/Postgres迁移兼容；不可使用真实凭据、生产服务、外发数据、发布、推送、打标签、部署或修改本机运行环境。只在本工作树开发，禁破坏性Git操作。新增真实测试含错误路径、权限、取消、重连和幂等；npm --prefix web run build、go test ./...、go vet ./...、前端测试、git diff --check，Linux交叉编译；记录无法执行的真实环境项。不要改测试削弱断言。无证据不得标为通过。

## 1.7 扩展：每台电脑的本地 Agent 中心（用户追加，1.8 交付前必验）
以下六项各自独立调度。复用 internal/agent/localagents 的目录，实际能力探测优先，设备详情增加手机可操作入口。每项必须做 UI→API→授权设备→响应闭环，不是对 Remote Agent 自己的普通聊天进行改名。禁止以演示数据、通用shell命令框、单纯文档和跳转链接代替；真实外部条件不足逐项说明。不要在开发机安装或调用真实Agent消费额度，测试用临时HOME、只读样例库和假CLI。
1.7agents 设备详情「Agent 中心」：Pi、Codex、Claude Code、OpenCode、Antigravity CLI、Valimart Harness 六个独立卡片，Windows/Linux 探测可信固定位置/受信PATH，区分桌面版与CLI、版本、就绪状态、登录未知、会话读写能力、离线/旧端降级、刷新、按设备隔离缓存。复用权限审批审计与协议，设备所有者显式启用，非所有者默认拒绝。敏感记录不经通用工具输出落库，设备端再鉴权。新增接口不暴露给模型直接批量读取。
1.7history 按电脑和Agent查看真实历史会话。Pi/Codex/Claude JSONL（含Codex archived_sessions），OpenCode标准SQLite session/message/part及新版；Valimart Harness .local/share/valimart-harness/opencode.db 与 opencode-local.db 独立库，实测 session_v2(id,directory,title,time_created,time_updated),session_message(id,session_id,type,seq),session_part(message_id,session_id,ordinal,type,data)，仅user/assistant的text；Antigravity CLI .gemini/antigravity-cli/conversation_summaries.db 的 conversation_summaries(conversation_id,title,preview,workspace_uris,last_modified_time,step_count)，会话正文仅有官方可靠记录时展示，不推测顺序。SQLite只读、忙超时、JSONL流式有界解析、分页/懒加载；列表标题项目时间状态消息摘要、搜索筛选、详情，授权项目隔离，拒绝路径穿越/软链/跨设备ID和超授权目录；不读凭据、隐藏推理、系统、工具内容，展示文本脱敏。测试六套格式。
1.7chat 新建及继续原生会话，首批Codex exec --json / exec resume 指定UUID、Claude Code -p --resume、Pi CLI真实适配；按设备选工作区、模型及Agent，安全stdin/结构化参数，逐段显示回答、停止、状态、断线重连、原生会话ID关联、同会话锁和幂等。设备本地明确授权，保留原生审批，不使用绕过权限标志；无法约束的运行须本机确认，无法审批则拒绝。严禁将继续伪装为新对话。确保新建后能继续，测试参数、取消与越权。
1.7connect 延续上项支持OpenCode、Antigravity CLI(agy)、Valimart Harness的原生新建和指定会话续聊，按实际版本--help/官方接口能力检测，不猜命令或错误复用OpenCode库。本机Valimart Harness旧版Programs/Valimart Harness/opencode-cli.exe、5版Programs/Valimart Harness 5/valimart.exe，桌面启动器不等同CLI。可通过明确配置且本机授权的官方接口/ACP接入。缺能力说明具体原因和受支持回退方式。六个均支持本系统内别名、置顶、归档/恢复、按项目过滤，不回写第三方库；仅官方支持时才提供原生管理。测试同名会话和跨设备隔离。
1.7install 每台电脑各Agent一键安装：六个卡片提供安装/升级、依赖检查、版本渠道说明、审批、进度日志脱敏、超时取消、安装后复检、已有安装不覆盖。仅可信固定官方分发源和锁定版本/完整性校验；无可信公开包的支持设备管理员本地预置受信签名/锁定SHA256的安装清单，浏览器不准传任意地址/命令。用户级优先，不自动提权，不跳过本机审批或登录，不执行下载脚本。每个Agent给出可验证安装路径或明确标注待配置。假安装器验证成功/失败/篡改/防重入。
1.7accept 逐一审查以上6种Agent和Windows/Linux每项能力，补齐UI和服务端缺口，测试新建→继续原生ID→停止→重新打开、会话历史、权限隔离及一键安装。docs/AGENT-MATRIX.md 列每个Agent的检测/历史/新建/继续/管理/安装实测、模拟、不可用及依赖，禁止把不可用项写成支持。1.7-review及final-review再次核对矩阵。禁止读取开发机真实历史或凭证。

## 1.8 扩展：按设备 Agent 中心和双向个人微信（必须在 final-review 前实现，非通知 webhook）
阶段映射以此为准：wx-core、wx-chat 在1.6-review之后执行，agents-index=1.7agents+1.7history，agents-chat=1.7chat，agents-more=1.7connect，agents-install=1.7install，1.7accept 后 channels-review。wx-chat 先接Remote Agent，1.7chat/1.7connect接原生Agent，channels-review核对。1.6-review 仅审查原有范围，扩展有独立验收。新增生产功能默认关闭，由设备所有者显式授权。全程模拟测试，禁止连接真实微信、安装或启动真实Agent、读用户实际会话/登录文件、向第三方发送数据、制造凭据、改默认Agent。
- wx-core 个人微信 iLink 渠道：按腾讯 @tencent-weixin/openclaw-weixin 2.4.10 协议，Go 实现可运行的扫码登录、状态轮询、过期重扫/注销、受信域名验证、getupdates 长轮询、sendmessage 回复（保留 context_token）、游标与消息ID精确去重、断网退避、失效提示、重启恢复、单账号单消费者。若确需官方插件则提供可运行配套桥接和配置。凭据加密存储，隔离账号/租户，禁止日志泄露；HTTP mock 端到端。复用 internal/server/weixin/message.go，按实际协议兼容。已核对协议：固定 https://ilinkai.weixin.qq.com/ilink/bot/ ，POST get_bot_qrcode?bot_type=3 传 local_token_list 空数组，GET get_qrcode_status?qrcode=... 可加 verify_code；iLink-App-Id bot、iLink-App-ClientVersion 132106、AuthorizationType ilink_bot_token、Bearer、X-WECHAT-UIN 随机uint32十进制文本base64；base_info.channel_version 2.4.10，get_updates_buf，sendmessage body 包msg。完成服务端通道、鉴权设置接口、可测试消息处理入口，交给 wx-chat 接入。
- wx-chat 在设置→机器人渠道加入个人微信，中文二维码扫码、状态、解绑、设备和工作区绑定、首次私聊安全配对（短效一次性码、限速且网页本人确认、严格绑定机器人+微信发送者+站内用户，拒绝群聊及未绑定）。接通已有Remote Agent对话和回复，普通文本直接对话；帮助、设备、切换、会话列表、新建、继续、状态、停止；按发送者隔离映射，持久化、重启不重复执行、长答分块、错误反馈。仅绑定授权项目，每轮复核权限，危险操作必须回站内或设备审批，微信不能授权或启用全控。加真实双向链路模拟测试和中文配置文档。
- agents-index 使用 internal/agent/localagents 目录现有定义做设备侧探测及真实历史读取；打通 daemon、协议、服务端鉴权、Web 设备详情→Agent中心。六种独立卡片 Pi/Codex/Claude Code/OpenCode/Antigravity CLI/Valimart Harness，检测安装版本和能力、离线提示、目录、项目过滤、搜索、分页、普通用户及助手对话详情、置顶/重命名/归档（本系统元数据，不破坏原始库）。Codex JSONL、Claude projects、Pi JSONL、OpenCode SQLite、Antigravity conversation_summaries.db、Valimart .local/share/valimart-harness/opencode.db(session_v2/session_message/session_part)，只读版本适配。仅设备本人授权且限定可见项目，逐请求校验；不扫描外部目录、不上传原始数据、工具、内部思考、凭据；夹具测试。
- agents-chat 真正的按设备原生会话创建、按原生ID续聊、流式、取消、互斥及断线恢复，接通网页和微信（Agent列表/切换/新建/继续），默认仍Remote Agent。先做 Codex exec --json / exec resume、Claude Code -p stream-json --resume、Pi RPC，标准输入及结构化参数，不经Shell，不绕过沙箱、授权或工具审批，权限无法保障则明确禁用。测试用假CLI和协议夹具。
- agents-more 完成 OpenCode、Antigravity agy acp（initialize/new/list/load/resume/prompt/cancel）、Valimart Harness 三家真适配，确认能力及独立数据根；禁止误用另一厂商的CLI、另起会话冒充续聊或直接改厂商DB。适配Windows及Linux，明确CLI版本/权限/登录前置条件。原生协议及UI链路测试。
- agents-install 按设备一键安装六种 Agent：可信官方来源固定版本清单、校验、系统架构/依赖/安装前预览、本地明确审批、进度、失败重试、重检版本、登录指引；不接收任意命令、脚本、URL，不自动提权或覆盖用户配置，来源不明的如私有Valimart使用管理员已验证的签名安装包渠道，无法核验禁用并列出缺口。安装测试仅假执行器。
- channels-review 审查并修复上述全部扩展，验证手机→微信→选设备→选Agent→新建→继续→回复及撤销授权，六个适配器+安装支持矩阵，越权、重放、长ID和并发覆盖。明确区分真实测试、mock和缺口，不能以空壳或只读代替会话续聊，不支持项须标明，未实现不能报READY。与原1.7/1.8共存，final-review也需复核。
