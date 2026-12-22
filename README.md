# Remote Agent · 云端控制面 + Windows 本地执行端

一套完整的 **Go 服务端 + Go Windows Daemon + 手机响应式 Web/PWA** 远程多设备编码 Agent 系统。支持手机远程控制、多人协作权限隔离（RBAC）、风险分级双端审批（手机 + Windows 系统托盘）、实时流式输出与全量审计日志。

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

## 许可证

MIT
