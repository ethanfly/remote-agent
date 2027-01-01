#!/usr/bin/env bash
set -euo pipefail

# Linux 初次安装示例（systemd）
# 用法：
#   sudo bash install-bt.sh [域名或公网URL，例如 https://agent.example.com] [监听端口，默认 8080]

APP_DIR="/opt/remote-agent"
LOG_FILE="/var/log/remote-agent/remote-agent.log"
PUBLIC_URL="${1:-}"
PORT="${2:-8080}"
BIN_SRC="./remote-agent-server"

if [[ $EUID -ne 0 ]]; then
  echo "请使用 root 权限执行: sudo bash $0"
  exit 1
fi

echo "==> 创建目录 $APP_DIR"
mkdir -p "$APP_DIR/data/updates" "$(dirname "$LOG_FILE")"

if [[ -f "$BIN_SRC" && "$(realpath "$BIN_SRC")" != "$(realpath "$APP_DIR/remote-agent-server" 2>/dev/null || echo '')" ]]; then
  echo "==> 复制二进制到 $APP_DIR/remote-agent-server"
  cp -f "$BIN_SRC" "$APP_DIR/remote-agent-server.new"
  chmod +x "$APP_DIR/remote-agent-server.new"
  mv -f "$APP_DIR/remote-agent-server.new" "$APP_DIR/remote-agent-server"
fi

if [[ ! -f "$APP_DIR/.env" ]]; then
  SECRET="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  if [[ -z "$PUBLIC_URL" ]]; then
    PUBLIC_URL="https://agent.example.com"
  fi
  echo "==> 生成初始配置 $APP_DIR/.env"
  cat > "$APP_DIR/.env" <<EOF
LISTEN_ADDR=127.0.0.1:${PORT}
PUBLIC_URL=${PUBLIC_URL}
DATABASE_URL=sqlite://${APP_DIR}/data/remote-agent.db
SECRET_KEY=${SECRET}
ALLOW_REGISTRATION=false
BEHIND_HTTPS_PROXY=true
SESSION_TTL=168h
PAIRING_TTL_SEC=300
AGENT_UPDATE_DIR=${APP_DIR}/data/updates
FREEHAND_ENABLED=false
# 可选：配置大模型实现 AI 自动对话执行
OPENAI_BASE_URL=https://api.openai.com/v1
OPENAI_API_KEY=
OPENAI_MODEL=gpt-4o-mini
LOG_FILE=
EOF
  chmod 600 "$APP_DIR/.env"
fi

if id -u www >/dev/null 2>&1; then
  chown -R www:www "$APP_DIR"
  touch "$LOG_FILE"
  chown www:www "$LOG_FILE"
fi

echo "==> 安装 systemd 服务（也可改用宝塔「Go 项目」或「Supervisor 管理器」托管）"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
if [[ -f "$SCRIPT_DIR/remote-agent.service" ]]; then
  cp -f "$SCRIPT_DIR/remote-agent.service" /etc/systemd/system/remote-agent.service
  sed -i "s|127.0.0.1:8080|127.0.0.1:${PORT}|g" "$APP_DIR/.env" || true
  systemctl daemon-reload
  systemctl enable --now remote-agent
  sleep 2
  systemctl --no-pager status remote-agent || true
fi

echo ""
echo "部署完成！请继续在宝塔面板完成最后 3 步："
echo "  1. 宝塔 -> 网站 -> 添加站点（绑定域名），并在 SSL 中申请 Let's Encrypt 开启强制 HTTPS"
echo "  2. 宝塔 -> 站点设置 -> 配置文件，参考 $SCRIPT_DIR/nginx.conf.tpl 添加执行端、实时视频、交互终端 WebSocket 与 SSE 反代规则"
echo "  3. 防火墙仅为站点放行 80 / 443，无需对外暴露 ${PORT}"
echo ""
echo "日志查看：tail -f $LOG_FILE"
echo "配置文件：$APP_DIR/.env（首次打开网页注册的第一个账号自动成为管理员）"
