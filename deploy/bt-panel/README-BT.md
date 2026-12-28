# Linux 部署指南

以下示例适用于面板、Supervisor 和 systemd，路径、账号和域名均可替换。**已有实例升级时，请沿用原来的工作目录、配置和服务管理方式**，避免启动第二个实例或创建空数据库。

## 1. 准备程序和配置

先按[主文档](../../README.md#快速开始)构建 Web。以下命令在 Linux amd64 环境的仓库根目录执行：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/remote-agent-server ./cmd/server
```

示例使用 `/opt/remote-agent` 作为工作目录，`/var/log/remote-agent` 作为日志目录。安装目录不要作为静态网站根目录。将二进制复制到工作目录，确保服务账号能读取配置、执行程序、写入数据和日志目录。模板默认使用 `www`，请按实际环境调整。

从 [`.env.example`](../../.env.example) 复制 `.env`，限制为仅服务账号可读，至少核对以下内容：

```dotenv
LISTEN_ADDR=127.0.0.1:8080
PUBLIC_URL=https://agent.example.com
BEHIND_HTTPS_PROXY=true
ALLOW_REGISTRATION=false
DATABASE_URL=sqlite:///opt/remote-agent/data/remote-agent.db
AGENT_UPDATE_DIR=/opt/remote-agent/data/updates
FREEHAND_ENABLED=false
```

请替换示例域名。`SECRET_KEY` 留空时，服务端会在工作目录下的 `data/.secret.key` 生成持久化密钥。使用 PostgreSQL 时，修改 `DATABASE_URL`。启用 FreeHand 前，确认已满足[运行要求](../../README.md#启用-freehand)。

## 2. 选择一种进程管理方式

| 方式 | 设置 |
| --- | --- |
| 面板 Go 项目 | 工作目录 `/opt/remote-agent`，程序 `remote-agent-server`，参数 `-env /opt/remote-agent/.env`，开启自启动。 |
| Supervisor | 按实际路径和账号修改 [supervisor.ini](supervisor.ini)，加入 Supervisor 配置并重载。 |
| systemd | 修改 [remote-agent.service](remote-agent.service)，安装到系统单元目录，重载后启用。 |

全新环境也可审阅 [install-bt.sh](install-bt.sh) 后用脚本配置 systemd。确保存在 `www` 用户和同名组，将 `remote-agent-server` 放在当前目录，保持脚本和 `.service` 模板位于同一目录：

```sh
sudo bash deploy/bt-panel/install-bt.sh https://agent.example.com 8080
```

脚本会创建数据目录、生成缺失的 `.env` 并安装服务。若同机已有 `remote-agent.service`（例如执行端），请改用手动安装并为服务端另选单元名称，避免覆盖。

## 3. 配置 HTTPS 和反向代理

将 [nginx.conf.tpl](nginx.conf.tpl) 的 `location` 规则合并到站点配置，核对端口和重复规则。使用可信 TLS 证书并强制 HTTPS，检查 Nginx 配置后重载。只对外开放必要的站点端口。

- 设备连接和交互终端需支持 WebSocket 升级。
- 用户事件和会话事件需关闭代理缓存、缓冲及压缩，以便实时显示输出。
- FreeHand 远程设备需通过 HTTPS 访问带短时令牌的上下文路径，避免在代理日志中记录令牌。执行与取消接口只供本机桥接进程调用。
- 不要公开配置文件、数据库、更新私钥或备份目录。

## 4. 验收与升级

先在受控网络注册首个管理员，再开放站点。检查 `/healthz`、`/api/v1/meta`、设备上线和会话实时输出。升级前参阅[备份与恢复步骤](../../README.md#升级与恢复)，保留数据和密钥。
