# Nginx 反向代理示例
# 使用方式：
# 1. 绑定域名，配置 TLS 证书并启用 HTTPS。
# 2. 将以下 location 规则合并到站点的 server { ... } 中。

# 远程设备通过短时令牌同步上下文，不在访问日志中记录令牌。
location ^~ /api/v1/internal/freehand/context/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 16m;
    proxy_cache off;
    access_log off;
}

# 桥接进程的执行与取消请求只走本机。
location ^~ /api/v1/internal/ { return 404; }

# WebSocket 长连接通道（执行端、交互终端、实时屏幕视频）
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

# SSE 实时流（手机端对话流、实时命令输出、审批推送通知）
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
    proxy_read_timeout 3600s;
    gzip off;
}

# 其余 API 与内置前端 PWA 页面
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
