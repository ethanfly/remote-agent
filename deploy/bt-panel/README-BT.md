# 宝塔面板（三丰云）部署指南

本服务端编译为 **Linux amd64 零依赖单二进制文件**（已内置前端 PWA 页面和纯 Go SQLite，无 CGO 依赖），可以直接放在三丰云服务器上通过**宝塔面板**统一管理。

## 一、上传文件

将以下文件上传到服务器 `/www/wwwroot/remote-agent/`（可用宝塔「文件」管理器上传）：

- `remote-agent-server`（由 `scripts/build.ps1` 或 CI 生成的 `bin/remote-agent-server-linux-amd64` 改名）
- `deploy/bt-panel/` 目录下的模板文件（`nginx.conf.tpl`、`supervisor.ini`、`remote-agent.service`、`install-bt.sh`）

## 二、选择一种宝塔托管方式（三选一）

### 方式 A：宝塔「网站 → Go 项目」（推荐，面板可视化启停）
1. 登录宝塔面板 → **网站 → Go 项目 → 添加 Go 项目**
2. 填写参数：
   - **项目执行文件**：`/www/wwwroot/remote-agent/remote-agent-server`
   - **启动命令参数**：`/www/wwwroot/remote-agent/remote-agent-server -env /www/wwwroot/remote-agent/.env`
   - **项目端口**：`8080`
   - **运行用户**：`www`
   - **绑定域名**：填写你的域名（例如 `agent.yourdomain.com`）
3. 勾选 **开机自启**，点击提交即可在宝塔面板直接启停、重启、查看日志。

> 记得先复制 `.env.example` 为 `/www/wwwroot/remote-agent/.env`，并修改 `PUBLIC_URL`、`SECRET_KEY`、`LISTEN_ADDR=127.0.0.1:8080`、`BEHIND_HTTPS_PROXY=true`。

### 方式 B：宝塔「Supervisor 管理器」（守护稳定，兼容旧版宝塔）
1. 在宝塔「软件商店」安装 **Supervisor 管理器**。
2. 将 `deploy/bt-panel/supervisor.ini` 内容添加到 Supervisor 配置（或放入 `/etc/supervisor/conf.d/`）。
3. 点击「重载配置」，即可看到 `remote-agent` 运行状态与日志 `/www/wwwlogs/remote-agent.log`。

### 方式 C：一键脚本（systemd 托管）
```bash
cd /www/wwwroot/remote-agent
sudo bash deploy/bt-panel/install-bt.sh https://agent.yourdomain.com 8080
```

## 三、配置 Nginx 反向代理 & SSL（关键步骤）

手机远程控制 PWA 和 Windows 本机 `wss://` 长连接都依赖 **HTTPS + WebSocket + SSE 关闭缓冲**：

1. 宝塔 → **网站 → 设置 → SSL** → 选择 **Let's Encrypt** 申请证书并勾选 **强制 HTTPS**。
2. 宝塔 → **网站 → 设置 → 配置文件**，将 [`nginx.conf.tpl`](./nginx.conf.tpl) 中的三个 `location` 片段合并到该站点的 `server { ... }` 块中（注意确认端口与 `.env` 的 `LISTEN_ADDR` 一致）。
   - `/ws/agent`：必须包含 `Upgrade` / `Connection "upgrade"`，否则 Windows Daemon 连不上。
   - `/api/v1/events` 与 `/api/v1/sessions/*/events`：必须设置 `proxy_buffering off;` 与 `gzip off;`，否则手机端实时输出会卡顿攒包。
3. **三丰云安全组 + 宝塔「安全」**：只需放行 `80` 和 `443` 端口；`8080` 只监听 `127.0.0.1`，更安全。

## 四、数据库选择

- **零依赖默认（推荐中小团队快速上手）**：`.env` 保持 `DATABASE_URL=sqlite:///www/wwwroot/remote-agent/data/remote-agent.db`，使用宝塔「计划任务」每日备份 `/www/wwwroot/remote-agent/data/` 目录即可。
- **PostgreSQL（多用户高并发推荐）**：在宝塔安装 PostgreSQL 管理器创建库后，将 `.env` 改为：
  ```env
  DATABASE_URL=postgres://账号:密码@127.0.0.1:5432/remote_agent?sslmode=disable
  ```
  服务端启动时会自动建表迁移。

## 五、首次使用

1. 手机浏览器访问 `https://agent.yourdomain.com`（可点「添加到主屏幕」作为 App 使用）。
2. 注册的**第一个账号自动成为管理员**（后续可在 `.env` 中保持 `ALLOW_REGISTRATION=false`，由管理员在后台添加同事账号）。
3. 在手机端「设备」页点击 **添加设备** 获取 6 位配对码，然后在 Windows 本机执行：
   ```powershell
   .\agentd.exe pair --server https://agent.yourdomain.com --code 你的6位码 --root "D:\work"
   .\agentd.exe install-autostart
   .\agentd.exe run
   ```

## 六、平滑升级

```bash
# 上传新版 binary 到 /www/wwwroot/remote-agent/remote-agent-server.new 后执行：
chmod +x /www/wwwroot/remote-agent/remote-agent-server.new
chown www:www /www/wwwroot/remote-agent/remote-agent-server.new
mv -f /www/wwwroot/remote-agent/remote-agent-server.new /www/wwwroot/remote-agent/remote-agent-server
# 然后在宝塔面板点「重启」即可（数据库结构向后兼容）
```
