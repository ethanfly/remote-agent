# 宝塔面板（三丰云）Nginx 反向代理片段
# 使用方式：
# 1. 在宝塔面板新建站点（绑定域名 + 申请 Let's Encrypt SSL 开启 HTTPS）
# 2. 站点设置 -> 配置文件 -> 将下面两个 location 片段合并到 server { ... } 中
#    （或者在「反向代理」添加目标 http://127.0.0.1:8080 后，再按需补充 /ws/agent 与 SSE 片段）

# WebSocket 长连接通道（Windows 本机 Daemon 主动连入）
location /ws/agent {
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
