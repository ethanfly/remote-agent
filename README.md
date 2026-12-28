# Remote Agent · 云端控制面 + Windows 本地执行端

一套完整的 **Go 服务端 + Go Windows Daemon + 手机响应式 Web/PWA** 远程多设备编码 Agent 系统。支持手机远程控制、多人协作权限隔离（RBAC）、风险分级双端审批（手机 + Windows 系统托盘）、实时流式输出与全量审计日志。

## v1.8.0 自动化与模型监控

在任务中心创建定时工作流、服务巡检和工作报告。展开「模型监控 · 用量与价格」，选择 UTC 日期，查看本人各模型的请求表现，填写每百万 Token 的人民币价格后保存。改价会重新估算该模型的历史数据。升级前停用计划并备份数据库，升级与回退步骤、计费范围见 [交付记录](docs/DELIVERY.md)。

## v1.7.0 开发工作台

同时更新服务端、Web 和设备端。保留原配置和会话，升级前备份数据库、设备配置与旁边的 .history 目录。旧设备缺少新能力时先升级，受限环境保持原始终端关闭。

- 在非受限会话申请交互终端并在设备确认。在项目会话打开文件与变更或项目 Git，检查 Diff 后再撤销、提交或推送。
- 在设备详情打开屏幕预览，按需开启自动刷新。剪贴板发送与拖放需要有效控制授权。
- 设备本人在设备详情启用 Agent 中心，选择授权项目。原生 CLI、历史格式和安装前提见[验收矩阵](docs/AGENT-MATRIX.md)，本地验证范围见[交付记录](docs/DELIVERY.md)。

## v1.6.0 任务工作台

升级前备份数据库和配置，保持 SecretKey 稳定。单实例服务启动时自动创建 background_tasks 和 notification_claims 表，给 chat_sessions 增加 project_json 列。旧会话可继续使用。回退前停止任务和项目会话，保留新增表列。旧版无法执行项目约束。

在控制台点「项目」，选择设备授权目录，填写模型、规则及以逗号分隔的环境变量名。选择会话后点「任务」，逐行输入步骤或生成 AI 计划，确认后加入队列。暂停在当前步骤结束时生效。重启后遇到「等待确认」，先核对会话和工具记录，再决定重跑或取消。

设置 PUBLIC_URL 为用户可访问的 HTTPS 根地址，在「任务与审批通知」中配置渠道、时区、免打扰时段及长任务阈值。详见[验收记录](docs/DELIVERY.md)。

## v1.5.0 升级与使用

升级前备份数据库和配置。启动服务时自动为 messages 增加 trace_json 文本列，旧消息默认留空。已有配置可继续使用，连接、首响应、流空闲和总时限默认分别为 10、180、90 和 600 秒，变量见 .env.example。回退时可保留新增列。

聊天中可停止整轮执行。失败后可继续生成文字，备用模型须在发送时确认。输入 /context 查看估算用量，/compact 压缩历史，/clear 清空模型上下文，原始记录仍可从历史查看。点「加载更早记录」翻页，展开工具卡查看输出。详见 [验收记录](docs/DELIVERY.md)。

## 核心架构

```text
手机 / PC 浏览器（响应式 Web / PWA）
  │  HTTPS（REST + SSE 实时流）
  ▼
Go 服务端（三丰云 / 宝塔面板 / Docker）
  ├── Auth & RBAC（用户认证、可选 TOTP 2FA、device_grants 权限矩阵）
  ├── Agent Runtime（OpenAI 兼容多轮工具调用 + 直连工具模式）
  ├── Policy & Approval（风险评估、HMAC 审批令牌、先到先得原子裁决）
  └── WSS Hub（按 device_id 长连接路由、断点日志补发）
        ▲
        │  wss://（本机主动连出，无需公网 IP / 端口映射）
        │
多台 Windows 本机 Daemon（agentd.exe 单文件）
  ├── 独立本地守卫（allowed_roots 防逃逸、保留名/ADS/UNC/软链接拦截）
  ├── 工具执行器（fs.read/write/edit/list、glob、grep、Job Object shell）
  ├── UTF-8 / GBK 智能解码 + 环形缓冲重连补发
  ├── Windows Credential Manager 存储 Token（零明文落盘）
  └── 原生 Win32 系统托盘（在线状态、本地确认弹窗、一键急停）
```

## 快速开始

### 1. 一键构建（Windows 本机）

```powershell
.\scripts\build.ps1 -Version 1.0.0
```

产出目录 `bin/`：
- `bin/agentd.exe` — Windows 本机执行端（零依赖单文件）
- `bin/remote-agent-server.exe` — Windows 服务端（本地体验）
- `bin/remote-agent-server-linux-amd64` — **Linux amd64 静态二进制（上传至三丰云宝塔面板）**

### 2. 部署服务端到三丰云 / 宝塔面板

详细步骤见 [`deploy/bt-panel/README-BT.md`](deploy/bt-panel/README-BT.md)：
- 支持宝塔 **「网站 → Go 项目」** 直接托管二进制（传参 `-env /www/wwwroot/remote-agent/.env`）
- 也提供 **Supervisor** 配置、**systemd** 单元与一键脚本 `deploy/bt-panel/install-bt.sh`
- 提供现成 Nginx 反向代理模板 `deploy/bt-panel/nginx.conf.tpl`（已适配 `wss://` `/ws/agent` 与关闭 SSE 缓冲）
- **默认纯 Go SQLite 零依赖**；如需 PostgreSQL，只需修改 `.env` 中的 `DATABASE_URL`

也支持 Docker Compose 部署：
```bash
docker compose up -d --build
```

### 3. 配对并启动 Windows 执行端

1. 手机或电脑打开 `https://你的域名`，注册第一个账号（自动成为管理员）。
2. 在「设备」页点击 **添加设备**，生成 6 位一次性配对码（5 分钟有效）。
3. 在 Windows 电脑执行：
   ```powershell
   .\agentd.exe pair --server https://你的域名 --code ABCDEF --name "我的开发机" --root "D:\work"
   .\agentd.exe install-autostart   # 当前用户登录自启（避免 Session 0 SYSTEM 隔离）
   .\agentd.exe run                 # 启动并显示系统托盘
   ```

> **常用命令**：`agentd status`、`agentd unpair`、`agentd update`、`agentd uninstall-autostart`、`agentd run --no-tray`。

## 安全设计亮点

- **双层守门**：服务端策略引擎 + Windows Daemon 本地 `guard` 独立校验风险等级与 `allowed_roots`，防止提示词注入或服务端被攻破后越权。
- **防篡改审批**：`args_hash` 绑定 `call_id + device_id + tool + 规范化 JSON 参数`，HMAC-SHA256 签发短期审批令牌。
- **仅限本机确认模式**：开启 `require_local_high_risk` 后，高危/致命命令拒绝手机代审，必须在 Windows 托盘弹窗人工放行。
- **Windows Job Object**：取消命令或超时会关闭 Job Handle 干净清理整棵进程树（防止 `node` / `go` 子进程残留）。
- **TOTP 2FA**：内置 RFC 6238 双因素验证。
- **签名自更新**：`agentd update` 校验 SHA-256 + Ed25519 签名后原子替换运行中的 exe（`.old` 备份机制）。

## 本地开发与测试

```bash
# 运行全部 Go 单元与端到端集成测试
go test -v ./...

# 启动前端开发服务器（代理到 127.0.0.1:8080）
cd web && npm install && npm run dev
```


## v1.4.0 新功能与安全模型

v1.4.0 将执行端扩展为 **Windows + Linux 双平台**（Windows 全功能含 Win32 托盘；Linux 支持 X11 屏幕截取与键鼠注入、`systemd`/桌面守护、滚动日志与自更新回滚）。

### 1. 屏幕预览与远程键鼠（安全隔离）
- **多显示器与去重**：支持主屏（`monitor_index=1`）、副屏（`2..N`）与全部屏幕（`-1`）截取；自动刷新启用 `skip_unchanged`，客户端按参数 + 图像 SHA-256 判同，画面未变化时直接复用旧帧——不重传图像、不覆盖 `captured_at`（前端不闪烁）、不新增审计记录。
- **截屏策略硬门禁**：`block_screen_capture`（彻底禁止截屏，完全控制也不能绕过）、`screen_capture_approval`（强制每次审批）、`screen_capture_owner_only`（仅所有者/管理员可截屏）。锁屏或 UAC 安全桌面下返回明确的 `screen_locked` 提示而非黑图。
- **远程键鼠 `input.control`**：
  - 风险级别 `high`，**永远不加入 LLM 工具 schema（`openAIToolsSchema`）与本地工具映射**，只能由用户在「屏幕预览与远程控制」界面显式发起。
  - **限时单一授权（Grant）**：默认 5 分钟（可配 30s–15min），同一时间只有一个操作者持有授权；其他用户申请返回 409，系统管理员可 `force` 接管。
  - **双重独立校验**：服务端 `ExecuteTool` 检查 `policy.allow_remote_input` + 当前操作者本人的有效 Grant；本地 Daemon `wsclient` **独立强制校验本地未过期 Grant** 与 `AllowRemoteInput`（`ApprovalToken` / `FullControl` 无法绕过本地 Grant）。
  - **本机确认与多重急停**：策略开启 `require_local_high_risk` 时，首次授权弹出被控电脑本机确认框；本地托盘「停止远程键鼠」菜单、本地急停（暂停）、心跳 `paused=true`、关闭预览窗口（默认）都会立即撤销 Grant。任何有操作权限的用户均可点击「停止控制（急停撤销）」。
- **坐标映射**：画面原生宽高 `width × height` 与虚拟屏偏移 `origin_x / origin_y` 精确换算绝对坐标，支持多显示器与负坐标扩展桌面。Linux 中文/Unicode 输入通过临时 keycode 映射实现并在按键后恢复原键盘映射。

### 2. 文件管理、批量命令与设备分组
- **文件管理器**（左侧「文件管理」）：面包屑导航、盘符/白名单快捷入口、单层目录浏览（`max_depth=1`），支持多文件分块上传（768KB 分块，首块覆盖、后续追加，可取消）、分块流式拼包下载、文本预览、图片预览（≤12MB）、新建文件夹、重命名/移动、删除（目录递归二次确认）。受目录白名单、防逃逸守卫与风险审批约束；`fs.read_base64` 审计库只存摘要，`fs.write_base64` 审计参数自动省略 base64 原文。
- **批量命令与 CSV 导出**：设备管理页支持复选设备并发执行预设或自定义命令（并发上限 3），实时展示每台状态/输出/错误/耗时并可中途取消，支持导出带 UTF-8 BOM 的 CSV；设备列表同样支持一键导出 CSV。
- **分组、标签与搜索**：策略弹窗支持设置分组（自动联想已有分组）与逗号分隔标签，设备页支持关键词搜索与分组下拉筛选。viewer 角色只读，文件与工具直连需 operator 及以上权限。

### 3. 连接稳定性与本地滚动日志
- **修复 50 秒周期断连根因**：此前客户端 `wsclient` 每次 `conn.Read` 使用 50s `context.WithTimeout`，而 `coder/websocket` 的 Ping/Pong 控制帧在内部处理后不返回数据，导致纯空闲时每 50s 触发读超时断开 + 1s 重连（51s 周期）。现改为连接生命周期 `ctx` 读取 + 主动 20s Ping 探活。
- **15 秒离线宽限期**：WS 断开后立即标记 `IsOnline=false` 以便路由判断，但 DB `offline`、离线 SSE 事件与离线告警延迟 15 秒触发；宽限期内重连无缝恢复不闪离线。
- **透明代理 Fake-IP 直连**：自动识别 `198.18.0.0/15` Fake-IP，通过 DoH 解析真实 IP 并直连 IP + 原域名 SNI，规避本地透明代理隧道故障（可在 `agent.json` 配置 `direct_ip` / `disable_direct_ip`）。
- **本地滚动日志**：`<UserConfigDir>/remote-agent/logs/agentd-YYYYMMDD.log`（权限 0600），跨天或超 16MB 自动切分，自动清理 7 天前日志；断线未发出的结果帧在内存队列（上限 32 条）缓存并在重连注册后补发。

### 4. 自更新回滚、外部看门狗与发布历史
- **备份命名与清理**：旧版本二进制备份为唯一名称 `<exe>.old.<pid>`（避免固定 `.old` 被占用导致更新失败），新版本稳定运行后自动延迟清理 `.old.*` 残留。
- **外部独立看门狗（`agentd watchdog --state ...`）**：更新替换二进制后拉起脱离父进程 Job Object 的独立看门狗进程（Windows 优先 `CREATE_BREAKAWAY_FROM_JOB`）。监控 `update-pending.json`：
  - 新进程启动后在确认前崩溃退出 → **立即回滚**到 `.old` 旧二进制并拉起；
  - 150 秒超时未完成 WS 注册确认 → 杀掉新进程，将失败二进制改名 `<exe>.failed.<ts>` 留档，恢复旧二进制并重新拉起，写入 `last-update-rollback.json`，旧版本上线后自动向服务端上报 `update_progress{phase:"failed"}`。
  - 新进程启动后也会在 90 秒内自检 WS 注册状态，失败时主动退出触发外部回滚；注册成功立即删除 `update-pending.json` 并上报 `done`。
- **发布历史与回滚**：
  - 每次 `/api/v1/agent/publish` 除更新「当前最新」清单外，还将二进制与 `manifest.json` 归档到 `data/updates/history/<os>-<arch>/<version>/`（每平台最多保留 20 个版本目录），公开下载端点为 `/api/v1/agent/download-history/{os}/{arch}/{version}`。
  - 「版本历史与回滚」弹窗可查看历史版本、向指定设备（含离线排队）推送指定版本实现降级回滚，或将任意历史版本一键「设为当前最新」（切换最新发布通道回滚）。
  - **离线排队更新**：离线设备推送更新返回 `200 {ok:true, queued:true}` 并写入 `pending_update_version`；设备上线注册后服务端自动补推该版本，下发过程与结果通过 SSE `device_update_progress` 实时推送给所有浏览器。

### 5. 异常告警、审计清理与 SQLite 在线备份
- **异常告警**（「系统设置 → 异常告警通知」，仅管理员）：
  - 支持通用 Webhook（JSON）、企业微信群机器人（text）、钉钉机器人（text + HMAC-SHA256 加签）、飞书机器人（text + HMAC-SHA256 签名）与 SMTP 邮件（465 隐式 TLS，其他端口可选 STARTTLS）。
  - SMTP 密码与 Webhook Secret 使用 `SecretKey` 派生密钥 AES 加密后落盘，接口只返回 `has_password` / `has_webhook_secret`，留空保持不变、输入 `-` 清除。
  - 支持离线（宽限期 + `offline_after_sec` 阈值）、恢复上线（此前触发过离线告警时）、更新失败、本机急停四类事件开关；同类同设备 10 分钟冷却；每次触发与测试都写入 `alert_events` 表（保留最近 500 条）并通过 SSE `alert_event` 实时推送。
- **在线备份与审计清理**：每天自动执行一次 `VACUUM INTO` 在线一致性备份（不锁库、不停服）到 `data/backups/`（目录 0700、文件 0600），同时复制归档 `signing.key`（`signing-<ts>.key`），两类各保留最近 7 份；管理员可在界面点击「立即备份」或下载备份文件。审计清理支持设置保留天数（默认 30 天，1–3650 可调），清理过期工具调用、已结束审批记录以及 7 天前无数据库记录的孤儿附件。

### 6. 一键发布脚本 `scripts/release.ps1`

```powershell
# 编译 Windows + Linux 执行端与 Linux 宝塔服务端（含完整测试与前端嵌入）
.\scripts\release.ps1 -Version 1.4.0 -BuildServer

# 编译并通过 API 上传发布到服务端，随后推送给全量设备（离线排队）
.\scripts\release.ps1 -Version 1.4.0 -SkipTests -Publish -PushAll `
  -ServerUrl https://agent.ethan.team -Username ethan -Password '***'

# 参数说明：-Platforms @("windows/amd64","linux/amd64") 默认双平台；
# -Cookie "ra_session=..." 或 -MfaCode 可用于已有会话/二步验证；登录接口同时返回 Bearer token。
```

### 7. 签名密钥（`signing.key`）备份与灾难恢复
- `signing.key` 位于服务端 `data/updates/signing.key`（权限 0600）。服务端在线备份会将 `signing.key` 一并复制为 `data/backups/signing-<时间戳>.key`（0600），也可在「系统设置 → 数据备份与审计保留」中直接下载 `.key` 备份文件到离线介质妥善保存。
- **恢复同一密钥**：将备份的 `.key` 文件内容（64 位 hex 或原始密钥字节）写回 `data/updates/signing.key`（保持 0600、`www:www` 属主），重启服务端即可，已配对执行端的 `update_pubkey` 无需任何改动。
- **私钥彻底丢失且无任何备份时的应急流程**：
  1. 在服务端生成新的 Ed25519 密钥对（例如备份并移除损坏的 `signing.key` 后重启服务，或在数据目录重新生成密钥对）。
  2. 在设备管理「策略与共享」或配对/更新配置中，将新公钥同步到各设备本地 `agent.json` 的 `update_pubkey` 字段（或通过 `shell.exec` / 现场修改执行），并重启各机 `agentd` 守护进程。
  3. **不需要重新配对 Token**——设备认证 Token 独立存储于系统凭据管理器（Windows Credential Manager），与更新签名公钥无关。
  4. 日常运维请勿随意轮换 `signing.key`，否则所有未更新 `update_pubkey` 的旧设备会拒绝自更新。

## 许可证

MIT
