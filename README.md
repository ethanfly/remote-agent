<div align="center">

<img src="docs/assets/readme/logo.svg" alt="Remote Agent Logo" width="88" height="88">

# Remote Agent

**把整台电脑，装进你的浏览器。**

自托管多设备控制平面 · FreeHand 与经典双引擎 · Computer Use 桌面助手 · 运行中实时引导与排队 · 个人微信协同

[![Release](https://img.shields.io/badge/release-v1.19.0-d9480f?style=flat-square)](https://github.com/ethanfly/remote-agent/tree/v1.19.0)
[![Go](https://img.shields.io/badge/Go-1.27.4-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React-19-20232a?style=flat-square&logo=react&logoColor=61dafb)](web/package.json)
[![Node](https://img.shields.io/badge/Node.js-22+-43853d?style=flat-square&logo=nodedotjs&logoColor=white)](Dockerfile)
[![Protocol](https://img.shields.io/badge/Protocol-v1.0-2e4458?style=flat-square)](proto)
[![Licenses](https://img.shields.io/badge/Licenses-MIT%20%2B%20AGPL--3.0-1b7a4b?style=flat-square)](#许可证)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/hero-dark.svg">
  <img src="docs/assets/readme/hero-light.svg" alt="Remote Agent 实时会话概览" width="100%">
</picture>

[亮点一览](#亮点一览) · [核心能力](#核心能力) · [快速开始](#快速开始) · [部署指南](#部署指南) · [配置参考](#配置参考) · [使用指南](#使用指南) · [接口与实时事件](#接口与实时事件) · [升级备份与回滚](#升级备份与回滚) · [安全清单](#安全清单) · [开发与测试](#开发与测试)

</div>

执行端（Windows / Linux）通过出站 WebSocket 主动连接服务端，被控设备**无需开放任何公网入站端口**。服务端将 React PWA 控制台嵌入单个 Go 二进制，支持 SQLite 零依赖运行或 PostgreSQL 生产部署。无论你在办公室电脑、家里的 NAS、云服务器还是手机浏览器上，都能安全地指挥分布在各处的机器。

> **v1.19.0** 新增 Agent 分屏工作台和 Windows H.264 实时视频。视频需要同步升级 Windows 执行端。可查看[本版完整源码](https://github.com/ethanfly/remote-agent/tree/v1.19.0)及[许可证](#许可证)。

| 我想做什么 | 从哪里开始 |
| --- | --- |
| 5 分钟内本地跑通 | 看[快速开始](#快速开始)：SQLite + 直连工具，无需模型密钥和 Docker |
| 正式部署到服务器 | 看[部署指南](#部署指南)：systemd 二进制、Docker Compose、源码或宝塔面板 |
| 边执行边补充要求 | 看[运行中发送：引导与排队](#运行中发送引导与排队) |
| 让两个编程助手并排工作 | 看[Agent 中心](#agent-中心)：打开项目、交接草稿、预览文件与 Git 变更 |
| 手动操作远程桌面 | 看[实时视频与远程键鼠](#实时视频与远程键鼠)：Windows H.264、1080p / 720p 与帧率统计 |
| 让 AI 看屏幕点鼠标 | 看[桌面助手 Computer Use](#桌面助手-computer-use) |
| 查接口与 SSE 事件 | 看[接口与实时事件](#接口与实时事件)，含 `curl` 可复现示例 |

---

## 亮点一览

- **双引擎 + 直连工具**：内嵌 Microsoft FreeHand 运行时（单 `bash` 工具闭环），或经典多工具（命令、文件、搜索独立调用），也可不经模型直接下发工具执行。
- **运行中继续发送（`steer` / `queue`）**：AI 正在干活时不锁输入框。可随时注入引导纠偏，或把后续任务排队依次自动执行，输入框与设置页均可切换。
- **看见画面再动手（Computer Use）**：视觉模型根据屏幕给出单步建议，每条建议最长有效 45 秒。每步都需在网页确认，执行前会复核画面与键鼠授权。普通对话与微信**永远没有键鼠工具**。
- **实时优先**：SSE 流式回复、工具输出实时追加、会话级 `session_running` 跨标签同步；整条队列链式执行时运行状态与 Loading 不闪断。
- **细粒度权限与审计**：目录白名单、只读/操作/所有者角色分级、风险分级审批、交互终端策略控制、敏感字段脱敏审计。
- **多入口协同**：网页 PWA、个人微信机器人（指令切换设备与项目会话）、定时任务与多步后台任务。
- **安全自更新**：Ed25519 签名的客户端发布与推送升级，启动发现未完成的升级版本不一致时自动回滚旧二进制。

---

## 核心能力

### 架构总览

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/architecture-dark.svg">
  <img src="docs/assets/readme/architecture-light.svg" alt="Remote Agent 架构图" width="100%">
</picture>

| 平面 | 组成 | 说明 |
| --- | --- | --- |
| 交互入口 | Web 控制台（PWA）· 个人微信 · 开放 REST/SSE | 桌面与手机自适应，PWA 可安装到桌面/主屏幕 |
| 控制平面 | `remote-agent-server`（单二进制） | 会话协调器、双引擎、FreeHand 桥接调度、策略审批、SSE 事件总线、SQLite/PostgreSQL、审计脱敏 |
| 设备平面 | `agentd`（Windows / Linux） | 主动出站 WSS 连接 `/ws/agent`；Shell 执行（Windows ConPTY）、文件与搜索工具、X11/桌面截屏、原生 Agent 桥接 |

### 执行方式对比

| 方式 | 执行位置 | 工具形态 | 适用场景 |
| --- | --- | --- | --- |
| FreeHand · 远程设备 | 当前在线的 Windows / Linux 设备 | 单个 `bash` 工具，微软 FreeHand 运行时循环 | 使用设备现有源码、依赖与工具链完成复杂工程任务 |
| FreeHand · 服务端沙箱 | 服务端按会话隔离的 Docker 容器 | 单个 `bash` 工具，默认无外网 | 验证脚本、处理临时数据；目标设备离线时也能跑 |
| 经典多工具 | 当前在线的远程设备 | `shell.exec`、`fs.read`/`write`/`edit`/`list`、`search.glob`/`grep` 等 | 需要逐步精确控制文件与命令、项目会话、断点续传（`resume_from`） |
| 直连工具 | 当前在线的远程设备 | 手动选择工具并填参数，不调用模型 | 零 Token 成本执行确定性操作，或在没有配置模型时应急排障 |

启用 FreeHand 后，普通对话默认使用 FreeHand + 远程设备；绑定了工作目录的「项目」会话默认使用经典多工具（可手动切换）。会话保存自己的引擎与执行位置；浏览器记住每个账号最近使用的设备、会话和主模型。

### 运行中发送：引导与排队

当 AI 正在执行一轮任务时，你不必干等它跑完，也不用打断它重来。网页输入框在运行期间**保持可发送状态**，同时保留醒目的红色「停止」按钮。

| 对比项 | 引导当前对话（`steer`，默认） | 排队模式（`queue`） |
| --- | --- | --- |
| 行为时机 | **不打断正在执行的工具**。当前步骤结束后、下一次调用模型前注入到上下文中 | 等当前轮次完整结束后，按入队先后顺序自动作为下一轮依次执行 |
| 适合场景 | 补充约束、纠正方向、临时追加一个小检查（「顺便看下磁盘」「别改那个文件」） | 安排一串连续任务（「先跑测试」→「修掉失败项」→「生成总结」） |
| 模型最终回答前到达 | 若模型已读完引导并准备收尾，而又有新引导到达，引擎会自动继续循环处理，不丢消息 | 在当前轮 `agent_done` 后以 `continued: true` 接续下一轮，Loading 不闪断 |
| 落库时机 | 被引擎真正读取注入时才写入历史并广播 | 开始作为下一轮执行时才写入历史并广播 |
| 撤回 | 面板点 `×` 撤回；若模型已读取则提示「已被模型读取，无法撤回」 | 未开始前可随时单条撤回或一键「清空待发」 |
| 自动转排队的情况 | — | `/compact`、`/context`、`/clear` 斜杠指令，以及超过 200 KB 的大段文本会自动按 `queue` 处理 |

使用与边界规则：

- **切换入口**：
  - 对话输入框下方点击「选项」（工具栏按钮上直接显示当前是 `引导` 还是 `排队`），在弹出面板里切换「运行中发送方式」，立即保存到账号。
  - **系统设置 → 运行中发送方式** 卡片（所有登录成员可见，不限管理员）也可切换，附两种模式说明。
  - 偏好按用户隔离持久化在服务端（`system_settings` 表键 `chat_input_prefs:<userID>`），同时在本机浏览器缓存一份以加快首屏显示。
- **待发面板**：消息在被真正消费前不会写入聊天历史，而是集中显示在输入框上方的待发卡片中，带模式徽章（引导/排队）、状态（待注入/注入中/待模型读取/排队中）、内容摘要和附件数。每个会话最多保留 **20 条**待发项，超出返回 `429`。
- **手动停止**：点击「停止」会终止当前轮、取消正在运行的模型/工具调用，并**清空所有待发消息**；未消费的引导与排队项不会写入历史，也不会继续执行。
- **链式执行中的安全约束**：排队的后续轮次开始时，会重新查询发送者账号是否存在、是否仍具备该设备的 `operator` 权限（`CanOperate()`）、项目目录授权是否仍有效；权限被收回的排队项会被跳过并写入 `> ...` 提示消息。单次授权（如本次备用模型）和断点状态不会跨轮次继承。
- **非网页入口保持单轮锁**：微信、定时任务、多步后台任务以及配置/删除锁运行期间，仍严格执行单轮互斥——此时调用发消息接口返回 `409`，不会被网页排队/引导串改。断点续传 `resume_from` 在运行中同样返回 `409`。
- **引擎覆盖**：经典多工具与 FreeHand 都支持引导注入。FreeHand 侧通过桥接层 `POST /steer` 队列实现，配合幂等 `steer_id` 与撤回墓碑（tombstone）防止在途请求「复活」已撤回消息；桥接轮末仍未被消费的引导在正常结束时自动转为 `queue` 接续执行，在手动停止时安全丢弃。

### 桌面助手 Computer Use

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/reel-computer-use-dark.svg">
  <img src="docs/assets/readme/reel-computer-use-light.svg" alt="Computer Use 单步确认流程动画" width="100%">
</picture>

桌面助手让视觉模型「看见屏幕、想一步、确认一步」，与日常对话彻底隔离：

1. **开启策略**：在 **设备管理 → 策略与共享** 允许远程键鼠控制，并确认设备截屏策略允许预览。支持声明了 `screen.capture` 和 `input.control` 能力的 Windows 交互桌面与 Linux X11 桌面。操作者需具备 `operator` 或更高角色。
2. **无人值守主机（可选）**：勾选 **无人值守 · 本人免客户端确认** 后，设备所有者发起控制时客户端自动激活限时授权。若同时开启了「高危操作仅限本机弹窗确认」，此例外需要支持 `input.unattended` 的新版客户端。默认未开启本机弹窗确认时，键鼠授权无需弹窗。
3. **开启远程控制**：在 **屏幕预览 → 开启远程控制（5 分钟）**。激活后可纯手动控制鼠标键盘，也可进入 **桌面助手 · Computer Use**。服务端重启后需重新在网页申请授权。主机需要有可访问的活动桌面——无人值守无法解锁系统锁屏或操作 Windows 安全桌面（UAC）。
4. **发送画面分析**：选择支持图片输入的视觉模型，填写具体操作目标，点击 **发送画面并分析**。当前整张截图与目标会发送给所选模型（不会自动换用备用模型）。发送前请留意显示器范围，隐藏密码、私聊等敏感内容。
5. **确认执行一步**：检查模型给出的坐标标记、按键或单行输入文本，点击 **确认执行一步**。

| 支持的桌面动作 | 安全保护机制 |
| --- | --- |
| 移动指针、左键单击、在当前指针位置滚动 | 单步建议**最长 45 秒有效**，仅可在产生建议的同一次键鼠授权内确认 |
| 常用导航按键（方向键、Enter、Esc、Tab 等） | 确认瞬间服务端**重新截屏复核**，画面或显示器位置变化则取消本次动作 |
| 单行文本输入 | **每一步都需在网页单独确认**，不支持一键全自动连点 |
| — | 「停止控制（急停）」立即撤销键鼠授权；关闭预览默认同样撤销 |
| — | 普通对话、经典多工具、FreeHand 与微信**均不挂载 `input.control` 工具** |

> 注意：动态页面、闪烁光标或时钟变化也可能触发画面复核保护，此时可刷新画面重试或切回手动操作。模型可能认错目标，确认前请核对标记位置。已经发送给模型的截图无法撤回。操作审计分别记录截屏、`computer.use.plan` 和实际键鼠动作；分析审计不保存目标文本、图片或建议内容，键鼠输入文本会被脱敏。

### 实时工作区与项目协作

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/reel-workspace-dark.svg">
  <img src="docs/assets/readme/reel-workspace-light.svg" alt="实时工作区与工具卡片动画" width="100%">
</picture>

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/workspace-dark.jpg">
  <img src="docs/assets/readme/workspace-light.jpg" alt="Web 控制台工作区实拍" width="92%">
</picture>
</div>

- **会话级运行状态**：会话列表的转圈标志代表服务端正在执行该会话（覆盖网页、微信和后台任务），切换会话或刷新浏览器仍准确恢复，多标签页通过用户级 SSE `session_running` 实时同步。
- **可折叠工具卡片**：显示原始工具名、中文动作摘要（自动识别浏览器、文件、搜索、构建命令）、真实 Diff 增删行统计、耗时和实时输出流，支持终止单条命令、选中输出片段交给 AI 分析。
- **项目工作区**：绑定设备上的项目目录后，可集中浏览文件、查看 Git 状态与 Diff、执行 Git 操作、查看历史快照。
- **手机端与策略页**：手机浏览器拥有独立底部导航与会话抽屉，同样能收发引导/排队消息、审批高风险命令。

| 桌面实拍 | 策略与安全实拍 |
| --- | --- |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/desktop-dark.jpg"><img src="docs/assets/readme/desktop-light.jpg" alt="桌面端控制台实拍"></picture> | <img src="docs/assets/readme/policy-dark.jpg" alt="策略与共享设置实拍"> |

<div align="center">
<img src="docs/assets/readme/mobile-dark.jpg" alt="手机端深色模式实拍" width="320">
</div>

### 模型中心

- **一个端点配置多个模型**：管理员进入 **模型中心 → 添加端点**，填写供应商（OpenAI 兼容、DeepSeek、Ollama、vLLM、自定义）、Base URL 与 API Key，点击 **拉取模型列表** 批量勾选保存。重新拉取会保留已有勾选，上游未开放 `/models` 时可手动添加模型 ID。修改地址后需重新输入密钥或显式清除。
- **思考等级与输出参数**：每个模型可设置别名、思考等级（自动 / 高 / 中 / 低 / 沿用上游）和最大输出 Token。自动模式优先采用上游公布的推荐值，其次按模型 ID 识别；遇到不支持推理参数的兼容接口可选「沿用上游」。保存后可逐个测试连通性。
- **备用模型**：在对话工具栏「选项」面板中指定「本次备用模型」。主模型连接失败或限流时自动切换重试（带熔断保护）；启用备用模型需每次确认上下文共享范围。备用授权仅限单次用户轮次。

### Agent 执行设置（管理员）

管理员在 **系统设置 → Agent 执行设置** 调整全站默认策略。保存到数据库后从下一条消息生效，**优先级高于环境变量**；点「恢复服务端默认」可清除覆盖。修改 `.env` 文件则需重启服务端。

- **轮次/步数上限**：FreeHand 默认不限轮次（`FREEHAND_MAX_TURNS=0`），经典多工具默认 16 步（`AGENT_MAX_STEPS=16`）。`0` 均表示不限；正整数按每条消息的模型循环次数计算，最后一次生成回答也计入。旧配置里显式写过的 `100` 仍然有效，可在界面改为 `0`。
- **上下文自动压缩**：FreeHand 默认开启，上下文超过窗口 75% 时用当前模型摘要较早内容并保留近期消息；可用 `AGENT_CONTEXT_WINDOWS={"模型ID":128000}` 指定模型窗口（未指定按 32768 Token 估算）。摘要会消耗模型用量。经典引擎按输入预算整理历史。
- **重复操作保护**：两个引擎默认开启。连续 5 次工具参数与结果均相同时暂停本轮（经典引擎按整批比较），可在检查后发送「继续」。即使轮次设为不限，单次请求超时、设备审批、手动停止依然有效。

### 启用 FreeHand

FreeHand 桥接脚本（`bridge_agent.py` / `bridge_server.py`）已通过 `go:embed` 内嵌进服务端二进制，并内嵌了 Microsoft FreeHand 运行时，**只需更新服务端二进制即可自动完成桥接升级**（内容哈希变化会触发桥接进程/容器自动重建）。

在能运行 Docker 的 Linux 主机上直接运行服务端时，确认运行服务端的系统账号能调用 Docker，然后在 `.env` 中配置并重启：

```dotenv
FREEHAND_ENABLED=true
FREEHAND_DEFAULT_ENGINE=freehand
FREEHAND_PYTHON_IMAGE=python:3.12-slim
FREEHAND_SANDBOX_NETWORK=none
```

- **执行位置**：「远程设备」模式下，命令最终下发到目标在线设备执行；「服务端沙箱」模式下，命令在服务端本机的 Docker 容器内执行。
- **纯远程设备用法**：如果只在设备上执行、不需要服务端沙箱，可设置 `FREEHAND_LOCAL_PYTHON=python3`（指向服务端本机 Python 3.9+ 解释器）以本地子进程方式运行桥接，避免构建/拉取沙箱容器。
- **沙箱隔离与限额**：沙箱网络默认 `none`（无外网，可改为 `bridge` 开启出站网络）；每个容器限制 1 核 CPU、768 MiB 内存、512 个进程。**切换执行位置不会自动同步项目文件。**
- **Docker 安全**：Docker 管理权限基本等同宿主机 root 权限。不要将 Docker daemon socket 或 FreeHand 桥接端口（默认 `18097`）暴露到公网。Docker Compose 部署若未挂载 `/var/run/docker.sock`，建议显式设 `FREEHAND_ENABLED=false`。

### OpenViking 记忆与经验技能（`ov-experience-memory`）

在 **Agent 扩展 → 记忆** 配置并启用 OpenViking 后，服务端内置 OpenViking 官方 [`ov-experience-memory`](https://github.com/volcengine/OpenViking/tree/main/examples/skills/ov-experience-memory) 经验检索技能的服务端适配版：

- **自动写入服务端 Skills**：服务端启动时自动将 `ov-experience-memory` 种子写入 `agent_skills`（来源 `openviking`），默认启用；已存在同名技能时不覆盖管理员的停用或修改。管理员也可在 **Agent 扩展 → Skills 技能** 点击 **「安装经验记忆 Skill」**（接口 `POST /api/v1/memory/install-experience-skill`）一键重新安装并启用。
- **同步进 OpenViking 技能库**：种子流程会在远端技能库尚无 `ov-experience-memory` 时，通过 `POST /api/v1/skills` 以内联 SKILL.md 方式自动推送（等效于 `npx skills add`，无需远端主机访问 GitHub），绝不覆盖远端同名技能；点击「安装经验记忆 Skill」按钮也会主动推送。
- **真正可调用的两个运行时工具**：该技能不只注入提示词，还会在 OpenViking 已启用时向经典引擎和 FreeHand 同时挂载原生工具 **`openviking_find`**（支持 `query`、`target_uri`、`limit`、`context_type`，默认 `limit=5`）与 **`openviking_read`**（精确读取 `viking://` 文件 URI 正文）。
- **密钥不出控制平面**：两个工具都在 Go 服务端通过 `memory.Client` 调用 OpenViking HTTP API，OpenViking API Key 永远不会下发到远程设备、沙箱或 shell 命令中。FreeHand 通过桥接扩展钩子 `tool_<name>` 回调服务端内部接口 `/api/v1/internal/freehand/ov-tool`（Bridge Key + 活跃 `run_id` + 会话/用户权限三重校验）执行。
- **审计与卡片展示**：每次调用都会写入 `tool_calls` 记录（`DeviceName: "OpenViking"`、低风险级别）并推送 `tool_created` / `tool_start` / `tool_done` SSE 事件，前端显示为普通工具卡片。
- **作用域与隔离**：仅在 OpenViking 已启用时注入技能提示词与工具；普通对话可用，项目会话、微信上下文、`resume` 断点续传和斜杠指令不会挂载该工具，也不会注入该技能提示词。既有「自动召回/自动保存」「同步远端 Skills」与手动搜索行为保持不变。

---

## 快速开始

目标：在**同一台电脑**上启动服务端并接入本机执行端。全程使用 SQLite 和「直连工具」，**不需要模型 API Key，也不需要 Docker**。

前置软件：Go（版本以 [go.mod](go.mod) 为准，当前 `1.27.4`）和 Node.js 22+（含 npm）。

### 1. 构建 Web 前端

服务端通过 `go:embed` 内嵌 `web/dist`，**首次编译服务端前必须先构建前端**：

```bash
cd web
npm ci
npm run build
cd ..
```

### 2. 配置并启动服务端

在仓库根目录新建 `.env`：

```dotenv
LISTEN_ADDR=127.0.0.1:8080
PUBLIC_URL=http://127.0.0.1:8080
BEHIND_HTTPS_PROXY=false
ALLOW_REGISTRATION=false
DATABASE_URL=sqlite://./data/remote-agent.db
# 本机快速体验先关闭 FreeHand，避免初始化桥接镜像；稍后可在模型与引擎中再开启
FREEHAND_ENABLED=false
```

启动服务端（进程已设置的环境变量优先于 `.env`）：

```bash
go run ./cmd/server -env .env
```

打开 <http://127.0.0.1:8080>。即使 `ALLOW_REGISTRATION=false`，**首个注册用户仍会被创建并成为管理员**；之后普通用户自助注册关闭，可在设置页由管理员手动创建成员。建议在对外开放公网访问前先完成首次管理员注册。

### 3. 配对设备

在网页进入 **设备管理 → 添加设备**，生成 6 位一次性配对码（默认有效期 300 秒）。另开一个终端执行：

> **安全警告 —— 务必显式指定 `--root`！**
> `agentd pair` 如果**不传 `--root`**，最终会把 `allowed_roots` 设为 `["*"]`（允许访问整台机器的全部目录）！
> 生产环境请务必将 `--root` 指定为明确需要授权的一个或多个工作目录（可重复传多个 `--root`）。

**Windows · PowerShell**

```powershell
go build -o bin/agentd.exe ./cmd/agentd
.\bin\agentd.exe pair --server http://127.0.0.1:8080 --code ABC234 --root "D:\work" --name "我的办公电脑"
.\bin\agentd.exe run
```

**Linux / macOS · Shell**

```bash
go build -o bin/agentd ./cmd/agentd
./bin/agentd pair --server http://127.0.0.1:8080 --code ABC234 --root "$HOME/work" --name "dev-linux"
./bin/agentd run --no-tray
```

`agentd` 参数说明：

| 子命令 / 参数 | 说明 |
| --- | --- |
| `pair --server <url> --code <6位码>` | 必填。服务端地址与一次性配对码 |
| `pair --root <dir>` | 可重复。授权目录白名单；不传默认 `["*"]`（全盘，慎用） |
| `pair --name <name>` | 可选。设备显示名，默认取主机名 |
| `pair --config <path>` | 可选。指定配置文件路径（默认 `<用户配置目录>/remote-agent/agent.json`） |
| `run [--no-tray] [--config <path>]` | 启动长连接执行端；`--no-tray` 用于 Linux 无托盘/后台运行 |
| `status` / `unpair` | 查看本地配对状态 / 解除本机配对 |
| `install-autostart` / `uninstall-autostart` | 安装 / 移除开机自启（Windows 启动项/任务计划，Linux systemd 用户服务） |
| `update` / `version` | 手动触发检查更新 / 输出版本号 |

设备 Token 保存在操作系统凭据管理器（Windows 凭据库 / Linux Secret Service 等），不落明文到 `agent.json`。设备上线后，回到网页 **直连工具 → `fs.list`**，填入刚授权的目录执行，能看到文件列表即代表链路完全打通。需要桌面通知与托盘常驻时，直接运行不带 `--no-tray` 的 `agentd run`。

> 跨机器使用时，`127.0.0.1` 指的是执行端自己！请先把服务端配好 HTTPS，再将 `PUBLIC_URL` 和 `agentd pair --server` 换成外部可访问的地址，例如 `https://agent.example.com`。

### 4.（可选）接入模型

进入 **模型中心 → 添加模型 / 添加端点**，填入 OpenAI 兼容接口地址、Key 和模型名并设为默认。也可以在 `.env` 里设置 `OPENAI_BASE_URL`、`OPENAI_API_KEY`、`OPENAI_MODEL` 作为全局默认模型。之后回到 **AI 对话** 选择模型即可让 AI 调用工具完成任务。

---

<a id="部署与安全"></a>
## 部署指南

生产部署三条路径任选其一。所有示例域名统一使用 `agent.example.com`，请替换为你自己的域名。

### 通用反向代理要求（Nginx 示例）

无论用哪种部署方式，外层反向代理都必须满足：**支持 WebSocket 升级**、**SSE 关闭缓冲与压缩**、**内部接口不对外暴露**、**附件上传体积足够**。可直接参考仓库内置模板 [deploy/bt-panel/nginx.conf.tpl](deploy/bt-panel/nginx.conf.tpl)，核心配置如下：

```nginx
# 放在站点 server { ... } 内；proxy_pass 端口与服务端 LISTEN_ADDR 保持一致
location ^~ /api/v1/internal/freehand/context/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 16m;
    proxy_cache off;
    access_log off; # 路径含一次性短时令牌，避免写入访问日志
}

location ^~ /api/v1/internal/ { return 404; } # 执行与取消接口只允许本机桥接进程调用

location ~ ^/(ws/agent(/video)?|api/v1/devices/[^/]+/(terminal|screen-video))$ {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
    proxy_buffering off;
}

location ~ ^/api/v1/(events|sessions/[^/]+/events)$ {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
    proxy_cache off;
    chunked_transfer_encoding on;
    gzip off;
    proxy_read_timeout 3600s;
}

location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 32m;
    proxy_read_timeout 120s;
}
```

服务端本身也会发送 `X-Accel-Buffering: no` 响应头。配置 TLS 证书后，将 `.env` 中 `PUBLIC_URL` 设为 `https://你的域名` 并设 `BEHIND_HTTPS_PROXY=true`（使会话 Cookie 带 `Secure` 属性）。

### 方式一：Linux 二进制 + systemd

适合大多数云服务器或自托管 Linux 主机，单二进制部署、内存占用小。

**1. 交叉编译或本机构建服务端**

在开发机（已构建好 `web/dist`）或服务器上执行：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/remote-agent-server-linux-amd64 ./cmd/server
```

也可以使用 `make build-linux`（内部自动先执行 `npm install && npm run build`）。纯 Go SQLite 驱动无 CGO 依赖，交叉编译产物可直接在任何 amd64 Linux 上运行。

**2. 安装到服务器**

```bash
sudo useradd --system --home /opt/remote-agent --shell /usr/sbin/nologin remoteagent || true
sudo mkdir -p /opt/remote-agent/data /var/log/remote-agent
sudo cp bin/remote-agent-server-linux-amd64 /opt/remote-agent/remote-agent-server
sudo chmod 755 /opt/remote-agent/remote-agent-server
```

在 `/opt/remote-agent/.env` 写入配置：

```dotenv
LISTEN_ADDR=127.0.0.1:8080
PUBLIC_URL=https://agent.example.com
BEHIND_HTTPS_PROXY=true
ALLOW_REGISTRATION=false
DATABASE_URL=sqlite:///opt/remote-agent/data/remote-agent.db
AGENT_UPDATE_DIR=/opt/remote-agent/data/updates
LOG_FILE=/var/log/remote-agent/server.log
# 服务器无 Docker 或未准备 FreeHand 桥接时先设为 false；启用方法见上文
FREEHAND_ENABLED=false
SECRET_KEY=
```

`SECRET_KEY` 留空时会在 `/opt/remote-agent/data/.secret.key` 自动生成 64 位随机十六进制密钥（权限 `0600`）。建议显式生成一个固定值并妥善备份，避免容器/目录重建后所有会话失效。执行 `sudo chmod 600 /opt/remote-agent/.env` 并确保 `remoteagent` 用户对 `/opt/remote-agent/data` 和 `/var/log/remote-agent` 有读写权限。

**3. 安装 systemd 单元**

仓库提供了模板 [deploy/bt-panel/remote-agent.service](deploy/bt-panel/remote-agent.service)。也可使用下面这个最小生产单元 `/etc/systemd/system/remote-agent-server.service`：

```ini
[Unit]
Description=Remote Agent Control Plane Server
After=network.target

[Service]
Type=simple
User=remoteagent
Group=remoteagent
WorkingDirectory=/opt/remote-agent
ExecStart=/opt/remote-agent/remote-agent-server -env /opt/remote-agent/.env
Restart=always
RestartSec=3
LimitNOFILE=65535
Environment=HOME=/opt/remote-agent

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now remote-agent-server
curl -fsS http://127.0.0.1:8080/healthz
```

> **工作目录注意**：SQLite 路径、`./data/.secret.key` 等相对路径都基于进程的 `WorkingDirectory`（或用绝对路径写全）。升级二进制时直接替换文件并 `systemctl restart`，不要新建第二个服务实例或改动数据目录。

### 方式二：Docker Compose（服务端 + PostgreSQL）

仓库自带 [Dockerfile](Dockerfile)（三阶段构建：Node 22 构建 Web → Go 1.27 静态编译 → Alpine 运行时，内置 `ca-certificates` 和 `tzdata`）与 [docker-compose.yml](docker-compose.yml)。

启动前先编辑 `docker-compose.yml`，**务必替换以下三处默认值**：

1. `POSTGRES_PASSWORD` 与 `DATABASE_URL` 里的 `change_me_strong_password` 改成同一个强密码。
2. `PUBLIC_URL` 改成你的 HTTPS 域名（如 `https://agent.example.com`），并将 `ports` 保持 `"127.0.0.1:8080:8080"`（由宿主机 Nginx/Caddy 反代，不直接暴露容器端口）。
3. 持久化 `SECRET_KEY`：填入固定随机密钥（可用 `openssl rand -hex 32` 生成）。**不要留空字符串给重要生产实例使用易失存储，且不要泄露到公开仓库。**

```bash
docker compose up -d --build
docker compose ps
curl -fsS http://127.0.0.1:8080/healthz
docker compose logs -f server
```

数据持久化在命名卷 `pgdata`（PostgreSQL 数据）与 `appdata`（`/app/data`，含自动生成的密钥文件、附件与更新包）中。升级代码后执行：

```bash
git pull --ff-only   # 或拉取你 fork 的分支
docker compose build server
docker compose up -d server
```

> **Compose 中的 FreeHand**：默认 Compose 文件没有挂载宿主机 `/var/run/docker.sock`，容器内无法启动 Docker 沙箱。若确定不使用 FreeHand，在 `server.environment` 中加上 `FREEHAND_ENABLED: "false"`（代码默认值是 `true`）。如需使用服务端沙箱，请自行评估挂载 Docker socket 的风险（等同于授予容器宿主机 root 权限）。

### 方式三：源码运行与宝塔面板

**源码 / Supervisor / 面板 Go 项目管理器**

构建 Web 和 Linux 二进制后，可在 Supervisor、系统服务管理器或面板「Go 项目」模块中托管：

- 运行目录：`/opt/remote-agent`（仅作示例，可按实际路径调整）
- 启动命令：`/opt/remote-agent/remote-agent-server -env /opt/remote-agent/.env`
- Supervisor 模板：[deploy/bt-panel/supervisor.ini](deploy/bt-panel/supervisor.ini)
- 宝塔 / 面板 Linux 部署详细指南：[deploy/bt-panel/README-BT.md](deploy/bt-panel/README-BT.md)
- 全新环境的 systemd 初始化脚本：[deploy/bt-panel/install-bt.sh](deploy/bt-panel/install-bt.sh)

使用面板或脚本前请注意：

1. **审阅脚本再执行**：`sudo bash deploy/bt-panel/install-bt.sh https://agent.example.com 8080` 会创建目录、生成缺失的 `.env` 并安装 `remote-agent.service`。若目标机已有同名 systemd 单元（例如执行端自启服务），请改用手动安装并为服务端另起单元名。
2. **面板 Go 项目设置**：工作目录设为二进制所在目录，启动文件选 `remote-agent-server`，启动参数填 `-env /绝对路径/.env`，运行用户与目录属主保持一致，开启开机自启。
3. **站点安全**：安装目录**不要**配置成网站的静态根目录，也不要让 Nginx 直接对外提供 `.env`、`data/`、`migrations/` 的访问。HTTPS 站点的 `location` 规则从 `deploy/bt-panel/nginx.conf.tpl` 合并到面板生成的反向代理配置里，并核对没有重复的 `location /`。

---

## 配置参考

配置加载规则（见 `internal/server/config/config.go`）：

1. `-env <path>` 指定的 `.env` 文件先被读入，但**不会覆盖进程已经存在的环境变量**。
2. 布尔变量接受 `1` / `true` / `yes` / `on`（不区分大小写）为真，其余非空值为假。
3. 除下列环境变量外，**系统设置 → Agent 执行设置** 中保存的数据库覆盖项会优先生效。

### 服务、网络与安全

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `LISTEN_ADDR` | `127.0.0.1:8080` | HTTP 监听地址。Dockerfile 内默认改为 `0.0.0.0:8080` |
| `PUBLIC_URL` | `http://127.0.0.1:8080` | 外部访问根地址，用于生成配对命令、链接与来源判断（结尾 `/` 会被去除） |
| `BEHIND_HTTPS_PROXY` | `false` | 位于 HTTPS 反代之后设为 `true`（会话 Cookie 加 `Secure`） |
| `CORS_ORIGINS` | 空（仅同源） | 允许跨域来源列表，逗号分隔 |
| `ALLOW_REGISTRATION` | `false` | 是否开放自助注册。关闭时仅首个用户可注册成为管理员，之后由管理员添加成员 |
| `SESSION_TTL` | `168h` | 登录会话有效期（Go duration 字符串，如 `24h`、`30m`） |
| `PAIRING_TTL_SEC` | `300` | 设备配对码有效秒数 |
| `LOG_FILE` | 空（输出到标准输出/错误） | 指定后服务端日志同时/写入该文件路径 |

### 数据库、密钥与存储

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DATABASE_URL` | `sqlite://./data/remote-agent.db` | SQLite 连接串或 PostgreSQL 连接串（如 `postgres://user:pass@host:5432/db?sslmode=disable`） |
| `SECRET_KEY` | 自动生成并写入 `./data/.secret.key` | HMAC / 令牌签名密钥，建议生产环境设为 64 位随机十六进制字符串并固定备份 |
| `UPLOAD_DIR` | 空（默认使用数据目录下附件目录） | 自定义用户上传附件存储目录 |

### 默认模型与请求超时

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `OPENAI_BASE_URL` | `https://api.openai.com/v1` | 全局兜底 OpenAI 兼容接口地址；在模型中心添加的模型配置优先使用 |
| `OPENAI_API_KEY` | 空 | 全局兜底 API Key |
| `OPENAI_MODEL` | `gpt-4o-mini` | 全局兜底模型名 |
| `LLM_CONNECT_TIMEOUT_SECONDS` | `10` | 建立模型 HTTP 连接超时（秒） |
| `LLM_FIRST_TIMEOUT_SECONDS` | `180` | 等待首个响应 Token 的超时（秒） |
| `LLM_IDLE_TIMEOUT_SECONDS` | `90` | 流式输出中相邻数据包的最大空闲间隔（秒） |
| `LLM_TOTAL_TIMEOUT_SECONDS` | `600` | 单次模型请求总超时上限（秒） |
| `AGENT_CONTEXT_WINDOWS` | 空 | JSON 映射指定各模型上下文窗口 Token 数，如 `{"my-model":128000}` |

### Agent 与 FreeHand

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AGENT_MAX_STEPS` | `16` | 经典多工具单条消息的默认最大模型循环步数，`0` 为不限；管理页保存值优先 |
| `FREEHAND_ENABLED` | `true`（代码默认） | 是否启用 FreeHand 引擎。无 Docker 且未配置 `FREEHAND_LOCAL_PYTHON` 的环境建议显式设 `false` |
| `FREEHAND_DEFAULT_ENGINE` | `freehand` | 普通新会话默认引擎（`freehand` 或 `classic`）；项目会话默认 `classic` |
| `FREEHAND_MAX_TURNS` | `0` | FreeHand 单条消息最大轮次，`0` 为不限；管理页保存值优先 |
| `FREEHAND_DIR` | 空（默认数据目录下） | FreeHand 运行时/桥接释放目录 |
| `FREEHAND_PYTHON_IMAGE` | `python:3.12-slim` | 服务端沙箱 Docker 镜像 |
| `FREEHAND_SANDBOX_NETWORK` | `none` | 沙箱容器网络模式：`none`（隔离无外网）或 `bridge`（允许出站网络） |
| `FREEHAND_BRIDGE_PORT` | `18097` | 本地桥接服务监听端口（仅回环地址通信） |
| `DOCKER_BIN` | `docker` | Docker CLI 可执行文件路径或名称 |
| `FREEHAND_LOCAL_PYTHON` | 空 | 指向本机 Python 3.9+ 解释器（如 `/usr/bin/python3`）。设置后桥接进程直接以本地 Python 运行，无需 Docker；沙箱执行仍需 Docker |

### 客户端自动更新与在线构建

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AGENT_UPDATE_DIR` | `./data/updates` | 存放签名后的 `agentd` 客户端包与 `manifest.json` 的目录；更新签名私钥默认也存于其下 `signing.key` |
| `AGENT_UPDATE_PUBKEY` | 空 | 可选，十六进制 Ed25519 公钥，通过 `/api/v1/meta` 下发供客户端校验更新签名 |
| `AGENT_UPDATE_PRIVKEY` | 空 | 可选，十六进制 Ed25519 私钥（Hex 编码种子/私钥）；留空时签名使用 `data/updates/signing.key` |
| `AGENT_BUILD_DIR` | `./data/buildsrc` | 「设备管理 → 在线构建客户端」使用的源码快照与构建工作目录 |
| `AGENT_BUILD_PLATFORMS` | `windows/amd64,linux/amd64` | 自动构建目标平台列表，逗号分隔 |
| `GO_BIN` | `go` | 服务端执行在线构建时调用的 Go 工具链路径 |

> 更换 `AGENT_UPDATE_PRIVKEY` 或删除 `data/updates/signing.key` 后，已配对设备保存的公钥与新签名不匹配，会拒绝安装新推送的客户端更新，需重新配对或先更新公钥配置。其他内部/运维环境变量（如 `FREEHAND_CONTAINER_NAME`、`SSH_INSTALL_ONLINE_WAIT`、`GOPROXY` 等）仅由特定子流程或测试按需读取。

---

## 使用指南

### 角色与权限矩阵

| 能力 | 未登录访客 | `viewer`（只读） | `operator`（操作者） | `owner`（设备所有者） | 管理员（`role=admin`） |
| --- | --- | --- | --- | --- | --- |
| 查看已授权设备、会话与历史 | — | ✓ | ✓ | ✓ | 按授权或管理范围 |
| 屏幕预览、申请键鼠控制 | — | — | 按设备策略 | 按设备策略 | 按权限与策略 |
| 实时视频 | — | — | 需本人激活的键鼠授权及截屏权限 | 同左 | 同左 |
| 设备 Agent 探测、历史、对话及安装 | — | — | — | 需启用设备 Agent | 仅限本人所有的设备 |
| 发送对话、运行中引导/排队、撤回待发 | — | — | ✓ | ✓ | 需具备目标设备操作权限 |
| 停止当前轮次、执行直连工具 | — | — | ✓ | ✓ | 需具备目标设备操作权限 |
| 修改引擎/执行位置、删除会话配置 | — | — | ✓ | ✓ | 按会话权限 |
| 审批待授权高危操作 | — | — | 按设备策略/授权 | ✓ | 按审批策略 |
| 修改设备策略、授权其他成员 | — | — | — | ✓（策略保存需所有者） | 管理员管理能力按各接口单独校验 |
| 模型中心全局配置、Agent 执行设置、成员管理 | — | 个人配置 | 个人配置 | 个人配置 | ✓ |

> 设备成员角色通过 **设备管理 → 策略与共享 / 成员授权** 分配（`viewer` / `operator` / `owner`）。所有写操作（发消息、直连工具、取消/清空待发、修改引擎配置）在服务端都独立校验 `role.CanOperate()`，前端禁用按钮只是体验层保护。

### 对话工具栏与附件

- **单行精简工具栏（桌面端与手机端统一）**：工具栏固定为一行，不再平铺多个下拉框导致换行拥挤——左侧依次是「附件（回形针）」「选项（含当前 `引导` / `排队` 模式徽章）」与一行省略的当前配置只读摘要（模型、引擎·执行位置、备用模型），右侧是「停止」（仅 AI 忙碌时出现）与「发送」。
- **集中「选项」面板**：点击「选项」弹出设置面板。桌面端浮在输入框正上方，手机端（≤680px）变为带遮罩与安全区留白的底部抽屉；点击遮罩、按 `Escape` 或点「完成」关闭。所有下拉仍使用项目自带 `Choice` 组件（禁用原生 `<select>`）。
  - 面板内集中了：**主模型**（项目会话模型跟随项目设置）、**运行中发送方式**（`引导对话` / `排队执行`，自动保存到账号）、**Agent 引擎**、**bash 执行位置**（仅未运行的空闲会话可修改，运行中禁用切换）、**本次备用模型**（启用后发送时需确认上下文共享）以及 **文件 / 图片上传** 入口。
- **附件**：点击工具栏回形针或选项面板内的「文件 / 图片」按钮上传，也可以直接在输入框 `Ctrl+V` 粘贴截图，或拖拽文件到窗口。单文件最大 **20 MB**（推送下发上限 20 MB），单张图片最大 **12 MB**。文本类文件会在服务端提取预览文本注入模型上下文（开启设备推送时全文内联上限 120 KB）；图片按 JPEG 缩略图以多模态内容发送给支持视觉的模型，同时原图也会落盘到执行环境。
- **AI 生成的文件 / 图片直接预览与下载（无需手动进文件管理找路径）**：
  - 模型回复中用 `![说明](绝对路径)` 引用的设备或沙箱图片会直接渲染为**内联缩略图卡片**，点击可打开大图灯箱（支持 `Esc` 关闭、新窗口打开），点「下载原图」直接保存到当前浏览器所在电脑（中文文件名原样保留）。
  - 模型用 `[名称](绝对路径)` 链接或正文反引号 / 裸写的绝对路径（如 `` `/root/xxx.png` ``、`D:\out\report.pdf`）提到的产出文件，会自动渲染为**文件卡片**（或图片缩略图）显示在回复内/末尾，提供「预览」与「下载」按钮；文本类文件（CSV/MD/JSON/代码/日志等）支持在线查看文本预览，已用链接内嵌过的路径不会重复出现在末尾列表。
  - 兼容 `file://` URL、URL 百分号编码、尖括号包裹的空格路径以及 Windows 反斜杠路径；常见图片/压缩包/音视频/Office 文档/PDF 等扩展名的裸路径也会自动识别。
  - **底层通道与权限**：远程设备文件复用受管工具 `fs.read_base64` 分块读取（单块 768 KB，预览上限 20 MB、下载上限 512 MB），完全遵循设备目录白名单、审批策略与操作审计；FreeHand 沙箱文件由服务端新增接口 `GET /api/v1/sessions/{id}/sandbox-file?path=...` 直接流式返回（无需 `docker exec`，严格限制在当前会话宿主挂载目录 `/fhdata/workspace/<session_id>/` 内，拦截 `..` 目录穿越和指向工作区外的软链接，支持 `?inline=1` 内联安全图片预览，其余类型强制 attachment 下载防 XSS）。提示词已同步要求模型生成产物时保存到工作目录并用绝对路径 Markdown 链接引用（不再使用 `file://`）。
- **附件真正写入执行环境（Windows / Linux / 沙箱通用）**：
  - **远程设备目标**（经典引擎与 FreeHand 一致，含 FreeHand 运行中的 `steer` 插话）：附件统一通过受管工具 `fs.write_base64` 写入设备执行目录下的 `remote-agent-uploads/<附件ID前12位>-<安全文件名>`（默认根目录为设备默认工作目录；项目会话自动映射到项目根目录，天然落在目录白名单内），返回解析后的**绝对路径**。不再使用写死 `%USERPROFILE%` 的 PowerShell base64 脚本（旧方式在 Linux 必败、非 `*` 白名单被拒、图片失败静默）。≤1.8 MB 单块原子写入，更大文件先分块写入 `.part` 再 `fs.rename` 原子改名（单块 base64 后约 2.35 MB，低于客户端 2 MB 追加限制与 4 MB WebSocket 帧上限），中途失败自动清理残留 `.part`。全程走设备目录白名单、审批策略与审计（`full_control` 且开启写入自动放行时立即落盘）。
  - **沙箱目标**（FreeHand `bash_target=sandbox`）：bash 实际在服务端 Docker 沙箱容器中执行，与远程设备文件系统不互通。附件由服务端原子写入会话宿主工作目录 `remote-agent-uploads/`，该目录已挂载到容器的 `/fhdata/workspace/<session_id>`，因此**无需启动容器或 `docker exec`** 即可落盘，直接把容器内绝对路径 `/fhdata/workspace/<session_id>/remote-agent-uploads/<安全文件名>` 告知模型。
  - **提示词契约**：每个附件都明确列出「已写入当前 bash 执行环境的绝对路径」或「未能写入的具体原因」；落盘失败时模型被要求如实说明原因，绝不假装文件已在设备上。

### Agent 中心

选择自己的设备，进入侧栏 **Agent 中心**（手机：**更多 → Agent 中心**），也可以从 **AI 对话 → 设备 Agent** 打开。首次使用时点击「启用设备 Agent」。「管理」会列出 Pi、Codex、Claude Code、OpenCode、Antigravity CLI 和 Valimart Harness 的安装状态及适用的签名升级包。部分设备只有历史记录可读，详见[兼容矩阵](docs/AGENT-MATRIX.md)。服务端 Skills、MCP 和 OpenViking 仍在 **Agent 扩展** 中配置。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/agent-center-dark.png">
  <img src="docs/assets/readme/agent-center-light.png" alt="本地模拟设备：并排打开 Codex 和 Claude Code，对照同一项目的两份回复或编辑交接草稿" width="100%">
</picture>

1. **选择项目**：历史按目录分组，可按标题、项目、摘要和别名查询。置顶、别名和归档标记只影响本站。每页最多 20 条会话；支持 `agents.history.v2` 的设备默认显示最近 20 条消息，可向前加载。历史会话沿用原目录。
2. **切换或并排**：按 `Ctrl+K` / `⌘K` 搜索已开标签、当前页历史和可用 Agent，方向键选择，回车打开。点击「并排」可同时查看两栏，窄屏只显示当前栏。最多打开 6 个标签，各自保留模型、草稿和执行进度，可单独停止。在同一设备上切到审批页再返回，进行中的对话和草稿仍在。未发送的草稿只在当前工作台内存中保留。
3. **交接回复**：例如在 Codex 的回复里选中一段，点「交接」并选择 Claude Code。未选文字时使用整条回复。目标 Agent 在同一工作目录打开，引用会追加到可编辑草稿，**检查后手动发送**。点击「引用」可将内容放入当前对话。每次发送限 8,000 个 UTF-8 字节，长交接引用会标明截断。
4. **核对文件与改动**：点击「文件」浏览已授权目录、预览文本、插入路径或引用内容。Git 状态、未暂存/已暂存差异及提交记录需要同一账号、同一设备、相同目录下已有的非沙箱 AI 项目会话。读取操作沿用设备审批和审计。

仅允许在设备已授权的本地绝对目录中运行 CLI。全盘授权且支持新版历史查询时可用 `*` 跨目录查看历史；实际执行时需指定目录，默认使用设备返回的主目录。每个 Agent 在每个工作目录只保留一个尚未取得原生会话 ID 的新对话。启用 `require_local_high_risk` 后每轮还需设备本机确认，Linux 需可用的图形确认环境。安装操作另需本机确认。Windows 支持识别 `~/.codex/packages/standalone/current` 中的独立版 Codex，CLI 原有的项目安全检查仍然生效。

### 实时视频与远程键鼠

进入 **设备管理 → 屏幕预览**，选择显示器，点击 **开启远程控制（5 分钟）**，按设备策略完成确认。授权激活后选 **1080p** 或 **720p · 省流**，点击 **实时视频 · 目标 30+ FPS**。默认完整显示所选桌面，可放大、缩放或使用触控板。开启键盘捕获后，`Esc` 先退出捕获，再退出放大模式。停止视频会重新请求一张完整截图；要撤销授权请点 **停止控制（急停）**，关闭预览默认也会撤销本人的授权。

- **环境**：执行端需要 Windows amd64/arm64、可访问的交互桌面和 Media Foundation H.264 编码器，并上报 `screen.video.h264`。浏览器需要安全上下文（HTTPS 或本机回环地址）、WebCodecs 和 H.264 解码支持。服务端、网页和执行端须配套更新；代理须转发两条视频 WebSocket。旧版执行端、Linux 或不支持解码的浏览器仍可使用 JPEG 截图。
- **权限与隐私**：同一台设备同时只允许一条视频流。连续观看须持有本人已激活的控制授权，符合截屏角色限制，且截屏允许自动放行。禁止截屏或要求逐次审批时不可开启。授权变更或到期、急停、锁屏、UAC 安全桌面、页面隐藏或连接中断都会停止视频。视频通道仅转发画面，审计保存起止事件、显示器、帧数等元数据。视频帧不落盘、不发给模型。使用[桌面助手](#桌面助手-computer-use)需要先退出视频模式。
- **怎么看帧率**：视频按比例缩放，上限为 1920×1080 或 1280×720。发送端目标 40 FPS，最多允许 8 帧等待解码确认。网页每约 2 秒显示接收、解码、绘制帧率及视频码率；以**绘制 FPS**判断画布更新速度。设备负载、画面复杂度、网络往返延迟、上行带宽和浏览器刷新率都会影响结果。出现卡顿可先切到 720p 或单个显示器。截图模式的「自动刷新」每 1.5 秒截一次图。

### 交互终端（浏览器原生 PTY）

在 **AI 对话工具栏** 点击「交互终端」（仅 **设备本人** 且满足 `full_control=true`、服务端及本机 `allowed_roots=["*"]`、`terminal_owner=本人`、非项目会话且设备在线支持 `terminal.v1` 时可用）。Windows 使用 `cmd.exe`，Linux 使用 `/bin/sh`。列举盘符不会获得不受限的终端权限；本人修改本机目录授权后需重启执行端。

- **免客户端授权弹窗（默认）**：终端授权与设备策略 **「高危操作仅限本机弹窗确认」**（`require_local_high_risk`）保持一致——该开关**关闭**（默认，所有未开启此开关的设备）时，网页打开终端**直连 Shell，不再在远程客户端弹窗等人点击**，也不再要求 Linux 桌面具备 `zenity`；管理员主动打开该开关时，每次新开会话仍会在设备本机弹窗确认。即使免本机弹窗，服务端仍强制校验设备归属、`terminal_owner`、`full_control`、目录 `["*"]`、Origin、未暂停/未吊销，每秒复查登录会话与策略，且 agentd 仍要求本地配对授予的 `allowed_roots` 含 `*`。
- **时长**：单个 PTY 会话最长 **2 小时**（不再受单条命令 `max_command_timeout_sec` 300 秒限制，WebSocket 也不再 6 分钟硬断）；保留 10 秒 ping 保活、每秒权限复查与本机急停立即断开。本机开启的输入控制授权仍独立受 `InputNeedsLocalConfirmation` 约束。
- **全新界面**：石墨黑 `#141413` 底、暖白 `#f2f1ed` 字、品牌朱橙 `#f0642b` 条形光标与激活线，完整 ANSI 配色与等宽字体（Cascadia Code / JetBrains Mono / Consolas）。桌面为悬浮圆角工作台窗口，手机（≤680px）为全屏贴边并适配 `safe-area` 刘海与底部安全区。
- **多标签与自动连接**：打开面板即自动创建并连接第一个终端（一次点击直达 Shell），最多 **4 个并行标签**；标签带实时状态圆点（绿在线 / 琥珀连接中 / 红断开），支持单独关闭标签、尾部 `+` 新建、`A-`/`A+` 调字号（11–20 记忆保存）。顶栏「会话」可查看并接管远端保留的会话；最小化到右下角浮动胶囊不会杀掉远端 Shell，只有主动关闭标签或点右上角 `×` 才会结束会话。断线自动按 `resume` 指数退避恢复并重放缺失序号输出，被其他窗口接管后可一键「重新接管」。
- **顺手工具**：「选区交给 AI」把鼠标选中的终端片段拼接上下文并过滤常见私钥/密码/令牌后送入聊天草稿（不自动发送）；「文本选取」把最近 100 行转成可选文本供触屏长按；支持复制（`Ctrl+Shift+C`）、粘贴（`Ctrl+Shift+V` 或剪贴板按钮，超长自动分片发送）、清屏、重连。底部可开关立体键帽快捷键栏（`Esc`、`Tab`、`Ctrl+C/D/Z/L/A/E/U`、方向键、`回车`、`粘贴` 等），触屏或窄屏默认展开。终端审计只记录 `event`/`session` 元数据，**绝不记录输入与输出内容**。
- **运行中切换会话**：切换会话不会中断后台正在运行的轮次；切回时 `GET /sessions/{id}` 的 `turn_active` 与 `pending_inputs` 会完整恢复 Loading、停止按钮和待发面板。

### 斜杠指令

| 指令 | 作用 | 运行中发送时的行为 |
| --- | --- | --- |
| `/context` | 查看当前会话的模型上下文用量、执行引擎与窗口设置 | 自动转为 `queue`，作为独立指令执行 |
| `/compact` | 手动压缩较早的聊天历史摘要（经典引擎） | 自动转为 `queue` |
| `/clear` | 清空模型可见上下文（保留网页聊天记录与操作审计） | 自动转为 `queue` |

### 个人微信协同

在 **系统设置 → 个人微信机器人** 选择本人设备并扫码绑定，然后在网页创建项目会话并生成配对授权。私聊机器人发送配对码，再回网页输入核对码完成绑定。最多可为微信授权 **10 个项目会话**（可跨设备）。

| 微信内发送 | 效果 |
| --- | --- |
| `设备` | 列出已授权的设备和会话序号 |
| `切换 2` | 切换到序号 2 的设备/会话 |
| `会话列表` | 列出可继续的历史会话 |
| `继续` | 继续执行当前会话的上一个任务 |
| `继续 2` | 恢复并接着执行第 2 个会话的任务 |
| 其他自然语言文本 | 作为一条新指令发送给当前选中的设备会话 |

**微信权限与安全边界**：

- 微信和网页**共用同一套设备执行策略**。开启「完全控制」后已配对微信可直接执行高危命令；关闭后按自动放行级别、风险分级与本机确认设置处理。
- 微信侧**不能**自行批准高危审批、不能修改设备权限或策略。
- 微信入口使用非链式单轮运行锁：某会话正在执行（无论由网页还是微信发起）时，微信新指令不会插入网页队列，也不会抢占当前轮次。
- 微信和网页普通对话都**不会获得 `input.control` 键鼠工具**，也不能通过网页/微信对话开启交互终端（交互终端入口仅限网页本人直连且独立于聊天引擎）。急停、目录白名单、截屏与键鼠授权、审计脱敏对微信同样生效。微信账号失控时，请立即在设备管理中「暂停设备」并在设置中解绑微信。

### 后台任务、定时任务与告警

- **多步任务（任务中心）**：把复杂目标拆成有序步骤后台执行，每步可审查状态与输出。后台任务同样占用设备单轮执行锁。
- **定时任务（计划任务）**：按 Cron / 周期在指定设备上执行提示词或脚本，运行状态通过用户级 SSE 同步到网页侧栏。
- **告警通知与维护备份**：管理员可配置告警渠道、查看告警事件，并在系统维护中触发数据库备份和审计清理。设备长期离线、磁盘异常、任务失败可触发通知（PWA 也支持 Web Push 订阅）。

---

## 接口与实时事件

基础路径：`/api/v1`。除公开接口外，所有接口都需要登录鉴权。

### 鉴权与通用约定

支持两种鉴权方式（任选其一）：

1. `Authorization: Bearer <token>` 请求头（推荐用于脚本与 `curl`）
2. 登录后服务端下发的 `HttpOnly` Cookie：`ra_session`（浏览器前端默认方式）

**登录获取 Token**（示例默认关闭自助注册，账号由管理员预先创建）：

```bash
BASE="http://127.0.0.1:8080"

TOKEN=$(curl -fsS -X POST "$BASE/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"你的密码"}' \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["token"])')

# 若账号启用了 TOTP 双因素认证，登录请求需额外带上 "totp_code":"123456"
```

登录响应示例（同时设置 `ra_session` Cookie）：

```json
{ "user": { "id": "usr_xxx", "username": "admin", "display_name": "Admin", "role": "admin" }, "token": "..." }
```

通用响应与错误约定：

- 成功：`200 OK`（读取/更新/删除）、`201 Created`（新建资源）、`202 Accepted`（异步轮次已受理）。
- 失败：JSON 格式 `{"error":"错误说明"}`。
- 常见状态码：`400` 参数错误；`401` 未登录/令牌过期；`403` 无权限（如只读角色发指令）；`404` 资源不存在或无权查看；`409` 会话执行冲突/断点失效；`429` 待发送队列满或请求过频；`500` 服务端内部错误。
- 分页游标：`GET /sessions/{id}` 支持 `?limit=50&before=<next_cursor>` 翻页，响应返回 `next_cursor`（空字符串表示没有更早记录）。

### 核心 REST 端点速查

| 分组 | 方法 与 路径 | 说明 |
| --- | --- | --- |
| 健康与元信息 | `GET /healthz` | 存活探针（无需登录） |
| | `GET /api/v1/meta` | 版本、协议版本、FreeHand 运行状态、是否需初始化等 |
| 认证与成员 | `POST /api/v1/auth/register` · `POST /api/v1/auth/login` · `POST /api/v1/auth/logout` | 注册、登录、退出 |
| | `GET /api/v1/auth/me` | 当前登录用户信息 |
| | `POST /api/v1/auth/mfa/setup` · `POST /api/v1/auth/mfa/enable` · `POST /api/v1/auth/mfa/disable` | TOTP 双因素认证管理 |
| | `GET/POST /api/v1/users` | 成员列表 / 创建成员（管理员） |
| 设备管理 | `GET /api/v1/devices` · `GET /api/v1/devices/{id}` | 设备列表与详情（含 `my_role`、`status`） |
| | `POST /api/v1/devices/pair-code` | 生成一次性配对码：`{"device_name":"PC","allowed_roots":["/work"]}` |
| | `POST /api/v1/devices/pair`（公开） | 执行端使用配对码换取 `device_token` 与 `device_id` |
| | `PATCH /api/v1/devices/{id}` · `DELETE /api/v1/devices/{id}` | 更新策略/名称/暂停状态 · 撤销设备 |
| | `GET/POST /api/v1/devices/{id}/grants` · `DELETE /api/v1/devices/{id}/grants/{userID}` | 设备成员角色授权管理 |
| | `POST /api/v1/devices/{id}/ssh-install` | Linux SSH 远程安装客户端（管理员） |
| 会话与对话 | `GET/POST /api/v1/sessions` | 会话列表（含 `running`） / 创建会话 |
| | `GET /api/v1/sessions/{id}` · `DELETE /api/v1/sessions/{id}` | 会话详情（含 `turn_active`、`pending_inputs`） / 删除 |
| | `POST /api/v1/sessions/{id}/messages` | 发送消息（支持运行中 `mode` 分流） |
| | `POST /api/v1/sessions/{id}/stop` | 手动停止当前轮并清空待发队列 |
| | `POST /api/v1/sessions/{id}/tool-run` | 不经模型直接下发工具执行 |
| | `PATCH /api/v1/sessions/{id}/agent-config` | 修改会话引擎（`agent_engine`）与执行位置（`bash_target`） |
| 运行中输入 | `GET/PUT /api/v1/chat/input-prefs` | 读取 / 更新个人「运行中发送方式」偏好 |
| | `DELETE /api/v1/sessions/{id}/pending-inputs/{inputID}` | 撤回单条待发消息 |
| | `DELETE /api/v1/sessions/{id}/pending-inputs`（或 `POST .../pending-inputs/clear`） | 清空全部待发消息 |
| 附件与工具调用 | `POST /api/v1/attachments` | 上传附件（`multipart/form-data` 或 JSON `name/mime/data_base64`） |
| | `GET /api/v1/attachments/{id}` | 下载附件（`?thumb=1` 获取缩略图），校验归属权限 |
| | `POST /api/v1/tool-calls/{callID}/cancel` | 取消单条正在执行的工具调用 |
| 审批与审计 | `GET /api/v1/approvals?state=pending` · `POST /api/v1/approvals/{id}/decide` | 审批列表 / 提交决定 `{"decision":"approved"|"denied"}` |
| | `GET /api/v1/audit` | 查询脱敏后的操作审计日志 |
| 模型中心 | `GET/POST /api/v1/models` · `PATCH/DELETE /api/v1/models/{id}` | 模型配置增删改查 |
| | `POST /api/v1/models/endpoint` · `POST /api/v1/models/discover` · `POST /api/v1/models/test` | 保存端点多模型 / 拉取上游模型列表 / 连通性测试 |
| Agent 中心 | `POST /api/v1/devices/{id}/agents/probe` · `POST .../agents/install` | 探测、检查签名包和确认安装 |
| | `POST .../agents/history` · `POST .../agents/chat` | 查询历史及标记；对话支持 `start`、`active`、`status`、`stop` |
| 桌面与键鼠 | `POST /api/v1/devices/{id}/screen-capture` · `GET /api/v1/devices/{id}/screen-preview` | 申请/获取屏幕截图预览 |
| | `GET .../input-control` · `POST .../input-control/grant` · `POST .../input-control/revoke` · `POST .../input-control/run` | 键鼠授权状态、授予、撤销（急停）及单次操作 |
| | `WS /api/v1/devices/{id}/screen-video?grant=…&monitor=…&width=…` | 同源登录会话；`grant` 为本次授权的 `granted_at`，`monitor` 为显示器编号或 `-1`，`width` 为 `1920` 或 `1280` |
| | `POST /api/v1/devices/{id}/computer-use/plan` | 发送目标与当前画面给视觉模型生成单步建议 |
| | `POST /api/v1/devices/{id}/computer-use/confirm` | 网页确认执行单步动作（触发画面复核） |
| 自动化与扩展 | `GET/POST /api/v1/schedules` · `GET/POST /api/v1/tasks` | 定时任务与多步后台任务 |
| | `GET/POST /api/v1/skills` · `GET/POST /api/v1/mcp` | Skills 与 MCP 服务器管理 |
| | `GET/PUT /api/v1/memory` · `POST /api/v1/memory/search` | 记忆配置与检索 |
| | `POST /api/v1/memory/install-experience-skill` | 安装/启用 `ov-experience-memory` 到服务端 Skills 并推送到 OpenViking 技能库（管理员） |
| | `GET/POST /api/v1/weixin` · `GET /api/v1/weixin/projects` | 个人微信机器人配置与授权项目管理 |
| 系统维护（管理员） | `GET/PUT/DELETE /api/v1/system/execution` | Agent 执行设置读取 / 保存 / 恢复默认 |
| | `GET/PUT /api/v1/system/maintenance` · `POST /api/v1/system/backup` | 维护策略与立即备份数据库 |
| | `GET /api/v1/system/backup/download/{file}` | 下载备份文件（鉴权保护） |

### 对话发送与运行中输入详解

#### `POST /api/v1/sessions/{id}/messages`

请求体字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `content` | string | 文本内容（纯附件消息可留空，服务端生成默认提示语） |
| `mode` | string | 可选，`steer` 或 `queue`。仅在会话正在运行网页链式轮次时生效；省略时使用该用户 `input-prefs` 偏好 |
| `model_id` | string | 可选。指定本次使用的模型配置 ID |
| `attachment_ids` | string[] | 可选。先通过 `/attachments` 上传获得的附件 ID，只能引用本人上传的附件 |
| `agent_engine` | string | 可选。新开会话轮次时设置 `freehand` 或 `classic`（空闲轮次会同步保存到会话） |
| `bash_target` | string | 可选。`device` 或 `sandbox` |
| `resume_from` | string | 可选。经典引擎断点恢复的消息 ID；**会话运行中传入该字段返回 `409`** |
| `authorized_backup` | object | 可选。本次授权的备用模型信息 `{ID, URL, Model}` |

**响应分支**：

1. **空闲时首发新轮次**（获取单轮锁成功并启动链式执行器）：`202 Accepted`
   ```json
   { "accepted": true }
   ```
2. **当前有网页发起的轮次正在运行且接收实时输入**：消息进入该会话的内存待发列表（不写历史表），返回 `202 Accepted`
   ```json
   { "accepted": true, "queued": true, "mode": "steer", "input_id": "in_xxxxxxxx" }
   ```
   `mode` 为最终生效的模式（若请求 `steer` 但内容是 `/compact` 等指令或文本超大，返回的 `mode` 会是 `queue`）。待发项状态随后通过 SSE `pending_inputs` 实时推送。
3. **冲突返回 `409 Conflict`**（消息不被接收，调用方需稍后重试或排队）：
   - 当前运行的是微信、定时任务、后台任务发起的非链式轮次（`chain=false`）。
   - 会话持有配置修改/删除锁（`turn_active` 仍为 `false`，但锁被占用）。
   - 请求带 `resume_from` 断点恢复。
   - 两条请求同时竞争空闲会话锁，后到的一条。
4. **队列已满返回 `429 Too Many Requests`**：该会话未消费待发项已达 20 条上限。
5. **权限拒绝返回 `403 Forbidden`**：角色为 `viewer`，或项目目录授权失效。

#### 偏好与待发项管理接口

```bash
AUTH=(-H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json")

# 1. 读取与修改个人运行中发送方式偏好（所有登录成员可用）
curl -fsS "${AUTH[@]}" "$BASE/api/v1/chat/input-prefs"
# -> {"input_mode":"steer"}

curl -fsS "${AUTH[@]}" -X PUT -d '{"input_mode":"queue"}' "$BASE/api/v1/chat/input-prefs"
# input_mode 非 steer/queue 时返回 400

# 2. 创建会话并启动首轮
SID=$(curl -fsS "${AUTH[@]}" -X POST \
  -d '{"device_id":"你的设备ID","title":"自动化巡检","agent_engine":"freehand"}' \
  "$BASE/api/v1/sessions" | python3 -c 'import sys,json; print(json.load(sys.stdin)["id"])')

curl -fsS "${AUTH[@]}" -X POST -d '{"content":"扫描日志目录并统计今天的错误类型","mode":"steer"}' \
  "$BASE/api/v1/sessions/$SID/messages"

# 3. 运行中继续发送：一条引导 + 一条排队
curl -fsS "${AUTH[@]}" -X POST -d '{"content":"顺便看看磁盘占用最高的三个目录","mode":"steer"}' \
  "$BASE/api/v1/sessions/$SID/messages"

curl -fsS "${AUTH[@]}" -X POST -d '{"content":"最后把完整结果写成 Markdown 报告保存到工作目录","mode":"queue"}' \
  "$BASE/api/v1/sessions/$SID/messages"

# 4. 查询会话详情中的待发列表（pending_inputs）
curl -fsS "${AUTH[@]}" "$BASE/api/v1/sessions/$SID" | python3 -m json.tool

# 5. 撤回某一条待发消息（将 <input_id> 替换为上一步返回的 input_id 或 pending_inputs[].id）
curl -fsS "${AUTH[@]}" -X DELETE "$BASE/api/v1/sessions/$SID/pending-inputs/<input_id>"
# 成功撤回未读取项：{"removed":true,"delivered":false}
# 已被模型读取无法撤回：  {"removed":false,"delivered":true}
# 该项已不在待发列表（幂等）：{"removed":false,"delivered":false}

# 6. 清空全部待发项（不影响当前正在执行的这一轮）
curl -fsS "${AUTH[@]}" -X DELETE "$BASE/api/v1/sessions/$SID/pending-inputs"
# -> {"cleared":2}

# 7. 停止当前轮并清空所有待发项
curl -fsS "${AUTH[@]}" -X POST "$BASE/api/v1/sessions/$SID/stop"
# -> {"cancelled":true}
```

`PendingInput` 对象结构（`pending_inputs` 数组元素与 SSE `pending_inputs.items` 元素一致）：

```json
{
  "id": "in_xxxxxxxx",
  "session_id": "chat_xxxxxxxx",
  "mode": "steer",
  "status": "steering",
  "content": "顺便看看磁盘占用最高的三个目录",
  "model_id": "mdl_xxx",
  "user_id": "usr_xxx",
  "username": "alice",
  "attachment_ids": [],
  "enqueued_at": 1798000000000
}
```

`status` 取值：`pending`（已入本地待发，尚未投递到桥接）→ `injecting`（正在向 FreeHand 桥接 POST）→ `steering`（桥接已接收，等待下一次模型调用读取）；`queue` 模式固定为 `queued`。被消费/开始执行后会从 `pending_inputs` 移除并转为正式 `message` 出现在历史中。

### SSE 实时事件流

服务端提供两条 SSE 流（`Content-Type: text/event-stream; charset=utf-8`，每 15 秒发送一次 `: ping` 心跳注释，自动发送 `X-Accel-Buffering: no`）：

| 路径 | 作用域 | 主要用途 |
| --- | --- | --- |
| `GET /api/v1/events` | 当前登录用户级 | 全局通知、会话运行状态变化（`session_running`）、跨会话审批提醒 |
| `GET /api/v1/sessions/{id}/events` | 单个会话级（需有会话查看权限） | 首帧快照 + 该会话所有回复流、工具输出、待发列表与轮次结束事件 |

**断线重连与游标**：每个事件帧带有 `id: <游标>` 字段。客户端断线重连时可传标准 `Last-Event-ID` 请求头（优先级最高）或 URL 参数 `?after=<游标>`。若游标已过期或无法续接，服务端会先发送 `event: snapshot`（`data` 为当前进行中的草稿消息 JSON 或 `null`）让客户端从 HTTP `GET /api/v1/sessions/{id}` 全量对齐。

```bash
# 订阅会话实时流（curl -N 禁用输出缓冲）
curl -N -H "Authorization: Bearer $TOKEN" "$BASE/api/v1/sessions/$SID/events"
```

典型事件帧格式：

```text
id: 1042
event: pending_inputs
data: {"items":[{"id":"in_abc","session_id":"chat_xxx","mode":"queue","status":"queued","content":"写报告","user_id":"usr_1","enqueued_at":1798000000000}]}

```

| 事件名 | 流作用域 | `data` 负载与说明 |
| --- | --- | --- |
| `snapshot` | 会话 | 当前流式草稿 `Message` 对象或 `null`；收到后应调 `GET /sessions/{id}` 对齐历史与 `pending_inputs` |
| `agent_start` | 会话 | `{model, model_name, ...}`：一轮模型循环开始，标记会话进入忙碌态 |
| `assistant_delta` | 会话 | 增量草稿片段（同一 `id` 为流式草稿 ID，聚合后追加显示） |
| `message` | 会话 | 正式落库的 `Message`（`role` 为 `user`、`assistant` 或提示；`tool` 角色的落库消息走工具事件，前端不重复渲染气泡）。运行中引导/排队消息在真正执行到它时才发出对应 `message` |
| `pending_inputs` | 会话 | `{"items":[PendingInput, ...]}`：**全量快照**（非增量补丁），直接替换当前会话的待发列表 UI；空数组表示已清空 |
| `tool_created` / `tool_start` | 会话 | 工具调用记录创建 / 开始在设备上执行 |
| `tool_chunk` | 会话 | `{"call_id":"...","data":"..."}`：实时追加的工具标准输出片段 |
| `tool_done` | 会话 | 工具执行完成（含最终 `status`、`output_text`、`error_text` 等） |
| `approval_created` / `approval_resolved` | 会话 | 高风险操作进入审批 / 审批完成或过期 |
| `memory_recalled` | 会话 | `{"count": N}`：本轮从记忆系统召回了 N 条记忆 |
| `session_updated` | 会话 | 会话元信息（标题、引擎、模型等）被更新 |
| `notice` | 会话 | `{"level":"warn","text":"..."}` 提示横幅 |
| `agent_done` | 会话 | 一轮结束。**普通结束**：`{"ok":true,...}`，`turn_active` 随后转为 false；**链式队列尚有后续任务**：包含 `"continued": true`，前端据此保持 Loading 与停止按钮不闪断，紧接着会收到下一轮的 `agent_start`；手动停止时 `ctx` 已取消，不会带 `continued` |
| `session_running` | 用户 | `{"session_id":"...","running":true|false}`：覆盖整个链式执行期只推一次 `true` 和一次最终 `false`，与 `turn_active` 对齐 |
| `native_chat` | 用户 | 原生 Agent 的 `device`、`provider`、`root`、`session_id`、`key` 和 `state`；多个标签共用事件流，按会话和轮次分别更新 |

### 设备端实时通道与内部接口

- **执行端 WebSocket**：`agentd` 连接 `/ws/agent`（协议 `v1.0`），使用配对时签发的 `device_token` 鉴权，双向传输工具调用、流式输出分片、审批回执、截屏帧、心跳与更新指令。反向代理必须允许 WebSocket Upgrade。
- **视频 WebSocket**：服务端通过原控制连接下发一次性会话 ID。执行端用设备令牌和 `X-Screen-Session` 连接 `/ws/agent/video`，服务端校验后转发到浏览器的 `screen-video` 连接。首条消息为显示器尺寸和原点，后续为 H.264 Annex B 二进制帧。浏览器每解码一帧回复 `+`；键鼠、终端和急停走各自的控制通道。
- **内部回调**：`/api/v1/internal/freehand/exec`、`ov-tool`、`cancel-exec` 与 `/api/v1/internal/freehand/context/{token}` 仅供同机 FreeHand 桥接进程通过回环地址调用（带 `X-FreeHand-Bridge-Key` 鉴权）。未携带有效桥接密钥的请求到达 Go 服务时由**鉴权中间件直接拒绝并返回 `401`**；同时仍建议按 Nginx 示例对公网 `/api/v1/internal/` 前置返回 `404` 做双层收敛。

---

## 升级备份与回滚

<a id="升级与恢复"></a>

升级前请先暂停定时任务，并等待正在运行的对话和后台任务结束（可在会话列表确认没有转圈状态）。

### 必须备份的内容

| 资产 | 默认位置 / 说明 |
| --- | --- |
| 数据库 | SQLite：`./data/remote-agent.db`（相对工作目录，或 `DATABASE_URL` 指定路径）。可在 **系统设置 → 系统维护** 发起在线备份并通过接口下载，或用 `POST /api/v1/system/backup`。PostgreSQL：使用 `pg_dump` 或云数据库快照 |
| 会话签名密钥 | 若未显式设置 `SECRET_KEY` 环境变量，备份 `./data/.secret.key`（丢失会导致所有已登录会话和加密存储凭据失效） |
| 更新签名私钥 | `./data/updates/signing.key`（或 `AGENT_UPDATE_PRIVKEY`）。更换私钥后已配对客户端会因签名公钥不匹配拒绝升级 |
| 上传附件 | `./data` 下的附件目录（或 `UPLOAD_DIR` 指定位置） |
| 配置文件 | `.env`（含数据库密码、`PUBLIC_URL`、模型密钥等敏感信息，离线妥善保管） |

### 服务端升级步骤

1. 完成上述备份，记录当前版本号（`curl -s http://127.0.0.1:8080/api/v1/meta`）。
2. 构建新版前端与二进制（`cd web && npm ci && npm run build && cd .. && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/remote-agent-server ./cmd/server`），或 `docker compose build server`。
3. 替换二进制并重启服务（`sudo systemctl restart remote-agent-server` 或 `docker compose up -d server`）。
4. 服务端启动时会自动执行 `migrations` 中的数据库结构迁移。
5. 验证：`/healthz` 返回正常 → 网页版本号已更新 → 设备重连上线 → 手动发一条测试指令确认流式输出与停止功能正常 → 恢复定时任务。

### 客户端（`agentd`）升级

- 支持网页推送签名更新（设备管理中的推送更新，或管理员全量推送）和客户端自更新；内置 Ed25519 签名校验。
- 客户端升级过程带有 `pending` 记录保护：若新版本启动时发现自身版本与待完成升级目标不一致（例如上次替换后启动失败），会自动回滚到旧二进制副本再退出重启。

### 回滚

- **服务端回滚**：数据库迁移通常是向前兼容的增量变更，但**跨大版本回滚前务必确认旧版本代码能兼容当前数据库表结构**。若不确定，停服并同时恢复「旧二进制 + 升级前同一时刻的数据库与附件备份」，切勿让新旧两个服务端进程同时写同一个 SQLite 文件或数据库。
- **回滚顺序**：先回滚服务端，确认稳定后再决定是否回滚设备端；新版本服务端通常兼容旧版本客户端协议，但新功能（如新版引擎特性）需要匹配的客户端能力声明。

---

## 安全清单

将服务端暴露到公网前，请逐项确认：

- [ ] 已完成首个管理员注册（或保持 `ALLOW_REGISTRATION=false`），管理员已开启 **TOTP 双因素认证**。
- [ ] `PUBLIC_URL` 为 `https://` 域名，`BEHIND_HTTPS_PROXY=true`，TLS 证书有效，HTTP 强制跳转 HTTPS。
- [ ] `SECRET_KEY` 已固定设置或 `./data/.secret.key` 权限为 `0600` 且已备份；`.env` 权限为 `0600` 且不在任何 Web 静态目录下。
- [ ] 反向代理已配置 WebSocket Upgrade、SSE 关闭缓冲与 `gzip off`，且 `/api/v1/internal/` 对公网返回 `404`。
- [ ] `agentd pair` 显式传了 `--root` 限定工作目录，**没有**裸用默认 `["*"]` 全盘授权。
- [ ] 成员按最小权限分配 `viewer` / `operator`；默认设备策略保持风险分级与审批，未对不可信成员开启「完全控制」。
- [ ] 交互终端策略符合预期：入口仅对 `owner_id == terminal_owner == 本人`、`full_control=true`、单一 `["*"]` 根目录的非项目会话开放；默认 `require_local_high_risk=false` 免本机弹窗直连，若设备位于他人可触达的桌面且希望每次弹窗确认，请在策略中开启「高危操作仅限本机弹窗确认」。Linux 通过 SSH 在线安装客户端时，当前安装器不校验 SSH 主机密钥指纹，对主机身份有严格要求时请通过已验证的 SSH 会话手动安装。
- [ ] 理解 FreeHand 沙箱与 Docker socket 的风险边界：不向外网暴露 `18097` 端口和 Docker daemon；不需要沙箱时保持 `FREEHAND_SANDBOX_NETWORK=none` 或关闭 FreeHand。
- [ ] 备份策略已验证可恢复（定期测试从备份恢复 SQLite / PostgreSQL 与密钥文件）。
- [ ] 理解数据出境边界：对话内容、上传文件、工具输出以及 Computer Use 屏幕截图会发送给你配置的模型服务商。发送前检查敏感信息。

---

## 开发与测试

### 常用命令

先构建前端（确保 `web/dist` 存在后再跑 Go 全量测试）：

```bash
cd web
npm ci
npm run build
node --test *.test.mjs   # 前端纯函数与状态逻辑单元测试（Node 22+ 可直接导入 .ts）
cd ..
```

在仓库根目录运行 Go 测试与静态检查：

```bash
go vet ./...
go test -p 2 ./... -count=1
```

在装有 Media Foundation、Node.js 和 Chrome 的 Windows 机器上，可从仓库根目录单独运行视频验收：

```powershell
go test ./internal/server/api -run '^TestScreenVideoChrome$' -count=1 -v -args '-video-chrome=C:\Program Files\Google\Chrome\Application\chrome.exe'
```

该用例使用 1920×1080 合成动画、实际 H.264 编码器、执行端、本机 WebSocket 中继和无头 Chrome。连续采集 4 个约 2 秒的窗口，每个窗口的接收、解码、画布绘制帧率都须达到 30 FPS。本地一次测试的绘制结果依次为 **34.33、39.94、39.97、39.93 FPS**，视频码率约 **3.04–3.34 Mbps**。测试不采集真实桌面，不包含公网传输和真实键鼠往返，不能据此保证每台设备都能稳定达到 30 FPS。

测试说明：

- 后端测试覆盖存储层（SQLite/PostgreSQL 方言）、设备 Guard 白名单、审批与风险策略、SSE 断线重连游标、FreeHand 桥接与经典引擎循环、会话运行状态互斥，以及运行中引导/排队的并发不丢消息、停止清空、撤回墓碑和 HTTP 权限隔离。
- 本机安装了 Python 3.9+（命令名 `python3` 或 `python` 可执行）时，`TestPythonBridgeSteerEndToEnd` 与 `TestPythonBridgeOpenVikingToolsEndToEnd` 会拉起**真实的 Python 桥接服务器与上游 `run_turn` 循环**，配合脚本化 OpenAI SSE 模型端做端到端引导消费/撤回/未消费交回，以及 `openviking_find`/`openviking_read` 注册、回调鉴权与不落 shell 验证；没有 Python 的环境会自动跳过这些用例。
- 前端测试使用 `node:test` + `assert`，直接 import `web/src/*.ts` 纯函数模块，无需额外测试框架依赖。
- CI 配置示例见 [deploy/ci.yml.example](deploy/ci.yml.example)（包含 `-race` 竞态检测）。

### Make 与 Windows 构建脚本

仓库根目录 [Makefile](Makefile) 提供以下目标（`VERSION` 默认 `1.19.0`，可通过 `SERVER_VERSION` 单独覆盖服务端版本）：

```bash
make web            # 安装前端依赖并构建 web/dist
make test           # go test -v ./...
make build-windows  # 构建 bin/agentd.exe 与 bin/remote-agent-server.exe（CGO_ENABLED=0）
make build-linux    # 构建 bin/remote-agent-server-linux-amd64
make build-all      # 同时构建 Windows 和 Linux 产物
make clean          # 清理 bin 与 web/dist
```

Windows PowerShell 环境也可使用 [scripts/build.ps1](scripts/build.ps1)，通过 `-Version` 指定客户端版本、`-ServerVersion` 指定服务端版本。

### 图标与客户端发布

- 服务端在线构建前会检查 `AGENT_BUILD_DIR/cmd/agentd/main.go` 中的源码版本与运行中的服务端版本。部署时同步同一提交的 `go.mod`、`go.sum`、`cmd/agentd`、`internal/agent`、`internal/winicon` 和 `proto` 及其依赖，防止给过期源码打上新版本号。

- 网页、PWA、Windows 客户端托盘和可执行文件图标统一源自 [web/public/icon.svg](web/public/icon.svg)。修改 SVG 后在仓库根目录执行 `go run ./cmd/genicon` 重新生成 ICO 和 `internal/winicon` 资源并一起提交；`go test ./cmd/genicon` 会校验它们是否一致。
- 客户端发布脚本 [scripts/release.ps1](scripts/release.ps1) 仅在显式指定 `-Publish` 时才上传发布包，发布目标必须用 `-ServerUrl` 或环境变量 `RA_SERVER_URL` 指定；`-PushAll` 会向在线设备推送更新。发布后，即使没有主动推送，执行端也会在启动 45 秒后以及每 6 小时检查并应用更新。
- 公开下载仅支持标准平台包名，如 `agentd-windows-amd64.exe`、`agentd-linux-amd64`。使用 `sign-update sign` 离线签名时可通过 `--privkey-file` 指定受保护的十六进制私钥文件，避免在命令行传递密钥内容。私钥应留在签名主机上，切勿提交到仓库。

### 目录结构速览

```text
cmd/
  server/          # 控制平面服务端入口（-env 指定配置文件）
  agentd/          # 跨平台设备执行端（pair/run/status/update/autostart）
  genicon/         # 从 icon.svg 生成各平台图标资源
  sign-update/     # 更新包离线签名工具
internal/
  agent/           # 执行端实现：executor、guard、updater、wsclient、localagents、autostart
  server/
    agent/         # 会话协调器、经典循环、FreeHand 管理器与内嵌桥接脚本、turn_inbox 引导/排队状态机
    api/           # REST、SSE、鉴权、审批、附件与桌面助手接口
    config/        # 环境变量与 .env 加载
    hub/ sse/      # 设备 WebSocket 连接中心与事件总线
  store/           # 数据访问层（SQLite / PostgreSQL）
migrations/        # 数据库版本迁移
proto/             # 服务端与客户端共享协议类型、风险策略结构
web/               # React 19 + Vite + TypeScript PWA 前端
deploy/            # systemd / Supervisor / Nginx 模板与面板部署脚本
docs/              # 设计、兼容矩阵与 README 视觉素材
```

## 许可证

Remote Agent 原有代码保留 [MIT License](LICENSE)。Agent 中心复用和改编了 [Kettu](https://github.com/KettuAI/Kettu) 的搜索、时间格式化和选区引用代码，版权归 **Copyright (C) 2026 Amigoer**。包含这些模块的组合版本按 [GNU AGPL-3.0](web/public/Kettu-LICENSE.txt) 提供，不附带担保。详见[上游版本与改动清单](web/src/kettu/README.md)及[上游附加许可](web/public/Kettu-LICENSE-EXCEPTION.txt)。本版未引入 affectUI 组件或 Kettu 品牌资源。

登录页、导航区和 Agent 管理页提供对应版本的源码入口。可免费[下载 v1.19.0 完整源码及构建脚本](https://github.com/ethanfly/remote-agent/archive/refs/tags/v1.19.0.zip)。修改后重新分发或提供网络服务时，请保留版权与许可声明，并将 [SourceLink](web/src/SourceLink.tsx) 指向实际运行版本的完整对应源码。

内嵌的 FreeHand 运行时来自 Microsoft FreeHand，其原始版权与许可证声明完整保留于 [internal/server/agent/freehand/LICENSE](internal/server/agent/freehand/LICENSE)，上游版本说明见 [UPSTREAM.md](internal/server/agent/freehand/UPSTREAM.md)。

更多设计与历史文档：[FreeHand 来源与版本](internal/server/agent/freehand/UPSTREAM.md) · [原生 Agent 兼容矩阵](docs/AGENT-MATRIX.md) · [Linux 部署详细指南](deploy/bt-panel/README-BT.md)
