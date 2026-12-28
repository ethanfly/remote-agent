# Remote Agent

**用手机或电脑管理自己的 Windows 和 Linux 设备。** 在浏览器里让 AI 检查项目、执行测试，或直接打开文件、运行命令、查看实时输出。执行端主动连接自托管服务，日常使用无需为设备开放入站端口。

[快速开始](#快速开始) · [执行方式](#执行方式) · [部署与安全](#部署与安全) · [升级与恢复](#升级与恢复) · [开发与测试](#开发与测试)

| 我想做什么 | 从哪里开始 |
| --- | --- |
| 排查一台设备的问题 | 在 **AI 对话** 选择设备和模型，或切到 **直连工具** 手动执行命令 |
| 在已有项目里开发 | 在 **项目** 绑定工作目录，查看文件、变更、Git Diff 和历史快照 |
| 把重复工作交给后台 | 在 **任务** 编排步骤、设置定时工作流、查看模型用量和配置通知 |
| 维护多台设备 | 在 **设备管理** 配对、分组、更新客户端，按需申请屏幕控制 |
| 与团队协作 | 在 **策略与共享** 分配权限，通过 **审批中心** 和 **操作审计** 核对高风险操作 |

## 快速开始

以下步骤在**同一台电脑**运行服务端和执行端。准备 Go（版本见 [go.mod](go.mod)）、Node.js 22 和 npm。先使用 SQLite 和直连工具，无需模型密钥或 Docker。

### 1. 构建 Web 控制台

在仓库根目录执行。Go 服务端会将 `web/dist` 嵌入二进制，首次编译前需先完成这一步。

```sh
cd web
npm ci
npm run build
cd ..
```

### 2. 启动服务端

在仓库根目录新建 `.env`，写入以下本地配置。已有配置请按需调整；进程环境变量优先于 `.env`。

```dotenv
LISTEN_ADDR=127.0.0.1:8080
PUBLIC_URL=http://127.0.0.1:8080
BEHIND_HTTPS_PROXY=false
ALLOW_REGISTRATION=false
DATABASE_URL=sqlite://./data/remote-agent.db
FREEHAND_ENABLED=false
```

```sh
go run ./cmd/server -env .env
```

打开 [本地控制台](http://127.0.0.1:8080)，注册首个管理员账号。`ALLOW_REGISTRATION=false` 会关闭后续自助注册。请在开放外部访问前完成首次注册。

### 3. 配对设备并验证连接

在 **设备管理 → 添加设备** 生成一次性配对码，默认有效期 5 分钟。另开终端，在仓库根目录执行对应平台的命令。将 `ABC234` 换成实际配对码，`--root` 换成已存在且愿意授权的目录。

**Windows · PowerShell**

```powershell
go build -o bin/agentd.exe ./cmd/agentd
.\bin\agentd.exe pair --server http://127.0.0.1:8080 --code ABC234 --root "D:\work"
.\bin\agentd.exe run
```

**Linux · Shell**

```sh
go build -o bin/agentd ./cmd/agentd
./bin/agentd pair --server http://127.0.0.1:8080 --code ABC234 --root "$HOME/work"
./bin/agentd run --no-tray
```

设备显示「在线」后，打开 **直连工具 → `fs.list`**，输入刚授权的目录并执行。看到文件列表即表示连接成功。需要开机自启时，可运行 `agentd install-autostart`；Linux 依赖 systemd。

> 跨设备使用时，`127.0.0.1` 指向执行端自身。请先[配置 HTTPS](#部署与安全)，再把 `PUBLIC_URL` 和 `--server` 改成自己的外部地址，例如 `https://agent.example.com`。

## 执行方式

在 **模型中心** 添加支持工具调用的 OpenAI 兼容模型，或配置 `OPENAI_BASE_URL`、`OPENAI_API_KEY` 和 `OPENAI_MODEL`。对话输入框下方可选择主模型、引擎、执行位置和本次备用模型。

| 方式 | 执行位置 | 适用场景 |
| --- | --- | --- |
| FreeHand · 远程设备 | 当前在线设备 | 使用已有的源码、依赖和工具链 |
| FreeHand · 服务端沙箱 | 按会话隔离的 Docker 容器 | 验证脚本、处理临时数据；已配对设备离线时也可用 |
| 经典多工具 | 当前在线设备 | 通过命令、文件、搜索等独立工具操作项目 |
| 直连工具 | 当前在线设备 | 手动指定工具和参数，无需模型 |

启用 FreeHand 后，普通会话默认使用 FreeHand 和远程设备；项目会话默认使用经典多工具，可手动切换。会话保存引擎和执行位置，浏览器记住最近使用的设备、会话和主模型。备用模型只用于本次发送，发送前需确认上下文共享范围。

### 一个端点配置多个模型

管理员打开 **模型中心 → 添加端点**，填写供应商、API Base URL 和密钥，再点 **拉取模型列表**。勾选要使用的模型后一次保存。重新拉取会保留已有选择，新增模型默认不勾选。上游未开放 `/models` 时可手动添加模型 ID。修改地址后需重新输入密钥或明确清除。

每个模型可单独设置别名、思考等级和输出参数。自动模式优先采用上游公布的推荐值或支持等级，再根据模型 ID 识别。未识别的模型沿用上游设置。遇到不接受推理参数的兼容接口，可选 **沿用上游**。保存后可逐个测试连接。

### 通过个人微信切换设备

1. 在 **系统设置 → 个人微信机器人** 选择本人设备并扫码登录。离线设备需上线后才能执行命令。
2. 在设置页新建项目会话，或使用已有项目。生成一次性配对码，私聊机器人发送配对码，再回网页输入核对码。请核对发送者和授权范围，所选会话的历史也会开放给该微信账号。
3. 最多可勾选 10 个项目会话，允许跨设备。私聊发送 `设备` 查看序号，`切换 2` 选择第 2 项。发送 `会话列表`、`继续 2` 可恢复对话。要调整可以访问的项目，在网页点 **管理授权**。

微信和网页共用 **设备管理** 中的执行策略。**开启完全控制后，已配对的微信也能直接执行高危命令。** 关闭后，按当前设备的自动放行、风险等级和本机确认设置处理。切换设备后使用目标设备的策略，无需重新配对。微信不能自行批准请求或更改设备权限。发送「继续」可接着执行当前任务，「继续 2」则选择第 2 个会话。

仅允许在本人已授权的远程设备和项目中执行。急停、目录限制、截屏及键鼠保护、原生 Agent 本机确认和审计仍生效。请妥善保护已配对的微信账号，失去控制时立即暂停设备并解绑。

### Agent 执行设置

管理员在 **系统设置 → Agent 执行设置** 中调整全站策略。保存到数据库后从下一条消息生效，优先于环境变量。选择「恢复服务端默认」可移除覆盖。修改 `.env` 需要重启服务端。

- FreeHand 默认不限轮次（`FREEHAND_MAX_TURNS=0`），经典多工具默认 16 步（`AGENT_MAX_STEPS=16`）。两者都支持 0 表示不限，正整数按每条消息的模型循环次数计算，最后一次生成回答也计入。已有配置显式填写的 `100` 仍有效，可在管理界面改为 `0`。
- FreeHand 默认自动压缩上下文，超过模型窗口的 75% 时尝试用当前模型摘要较早的内容，保留最近的消息。可设置 `AGENT_CONTEXT_WINDOWS={"模型ID":128000}` 指定窗口；未指定时按 32768 Token 估算。摘要会产生模型用量，关闭后不自动请求摘要。经典引擎继续按输入预算整理历史。
- 两个引擎默认开启重复操作保护。连续 5 次工具参数和结果均相同时暂停本轮（经典引擎按整批比较），可检查进度后发送「继续」。不限轮次仍会消耗模型额度，单次请求和命令的超时、设备审批、手动停止均有效。

### 启用 FreeHand

在能运行 Docker 的 Linux 主机上直接运行服务端，确认服务账号可调用 Docker，再修改 `.env` 并重启：

```dotenv
FREEHAND_ENABLED=true
FREEHAND_DEFAULT_ENGINE=freehand
FREEHAND_PYTHON_IMAGE=python:3.12-slim
FREEHAND_SANDBOX_NETWORK=none
```

- 服务端内嵌 [Microsoft FreeHand](https://github.com/microsoft/FreeHand) 运行时，模型通过单个 `bash` 工具调用执行环境。首次启动可能需要拉取 Python 镜像。
- 只在设备上执行时，可用 `FREEHAND_LOCAL_PYTHON` 指向本机 Python 解释器运行桥接进程。服务端沙箱仍需 Docker。
- 沙箱默认无外网，每个容器限制为 1 核 CPU、768 MiB 内存和 512 个进程。**切换执行位置不会同步项目文件。**
- `/context` 可查看 FreeHand 执行设置或经典引擎的上下文用量。经典引擎可用 `/compact` 手动压缩历史。`/clear` 清空模型上下文，保留历史记录和操作审计。

## 部署与安全

1. **构建服务端**：构建 Web 后运行 `go build -trimpath -o bin/remote-agent-server ./cmd/server`。使用专用账号和持久化工作目录，参见 [Linux 部署指南](deploy/bt-panel/README-BT.md) 和 [配置示例](.env.example)。
2. **接入 HTTPS**：设置 `PUBLIC_URL` 和 `BEHIND_HTTPS_PROXY=true`。反向代理需支持设备及交互终端的 WebSocket 升级，并关闭 SSE 缓冲。参见 [Nginx 模板](deploy/bt-panel/nginx.conf.tpl)。
3. **验收**：访问 `/healthz` 检查服务，访问 `/api/v1/meta` 查看版本与 FreeHand 状态。用测试设备核对配对、实时输出、审批和拒绝流程。

也可以使用 [Docker Compose 示例](docker-compose.yml) 运行服务端和 PostgreSQL。先替换域名、数据库密码和连接串，持久化密钥。示例容器未配置 Docker 管理权限，建议在 `server.environment` 中设置 `FREEHAND_ENABLED: "false"`，再运行 `docker compose up -d --build`。

### 权限与数据保护

- 只授权必要的工作目录。`--root` 可重复指定。按设备分配只读、操作或管理权限，建议管理员启用双因素认证。
- 保留设备风险策略和审批。交互终端需单独申请并由设备端确认，受限工作区和项目会话禁用该入口。屏幕控制另需授权。
- Linux 支持通过 SSH 安装。当前安装器未校验 SSH 主机密钥；需要验证主机身份时，请通过已验证的 SSH 连接手动安装。
- Docker 管理权限通常等同于主机高权限。不要向公网开放 Docker 或内部桥接端口。
- 对话、附件和工具输出可能发送给所选模型。发送前检查敏感信息；不要提交 `.env`、配对码、私钥、数据库、日志或备份。

## 升级与恢复

**更新 Web 需要重新编译并重启服务端。** 设备端可以单独升级。

1. 暂停定时工作流，等待运行中的任务结束。备份当前程序、配置、数据库和附件。SQLite 可在系统设置中发起备份；PostgreSQL 请使用数据库备份工具。
2. 妥善保存 `SECRET_KEY`（留空时为 `data/.secret.key`）和更新签名私钥（默认 `data/updates/signing.key`）。更换签名私钥后，已配对设备可能拒绝更新。
3. 替换服务端程序并重启。服务端启动时自动迁移数据库。核对版本、设备重连和任务状态后恢复计划；遇到「等待确认」先检查已执行的步骤。
4. 回退前确认旧版兼容当前数据库结构；如不兼容，停服并恢复同一时间点的程序、配置与数据。

## 开发与测试

先构建 Web，再从仓库根目录运行：

```sh
go vet ./...
go test ./...
cd web
node --test *.test.mjs
npm run dev
```

Windows 下可使用 [构建脚本](scripts/build.ps1)。`-Version` 指定客户端版本；服务端默认采用源码中的版本，可通过 `-ServerVersion` 覆盖。使用 Make 时对应 `VERSION` 和 `SERVER_VERSION`。

网页、PWA 和 Windows 客户端、托盘、服务端共用 [icon.svg](web/public/icon.svg)。更换图标后，在仓库根目录执行 `go run ./cmd/genicon`，将生成的 ICO 和 `internal/winicon` 下的 Windows 资源一并提交。`go test ./cmd/genicon` 会检查它们与 SVG 是否一致。

[客户端发布脚本](scripts/release.ps1) 仅在指定 `-Publish` 时上传，发布目标须用 `-ServerUrl` 或 `RA_SERVER_URL` 指定。`-PushAll` 会向设备推送更新。

更多资料：[原生 Agent 兼容矩阵](docs/AGENT-MATRIX.md) · [历史交付与验证记录](docs/DELIVERY.md) · [FreeHand 来源与版本](internal/server/agent/freehand/UPSTREAM.md)

## 许可证

MIT。内嵌的 FreeHand 运行时保留 [Microsoft 原始许可声明](internal/server/agent/freehand/LICENSE)。
