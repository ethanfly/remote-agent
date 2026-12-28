package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
)

const maxSSHOutput = 16 * 1024

type limitedOutput struct {
	buf bytes.Buffer
	max int
}

func (l *limitedOutput) Write(p []byte) (int, error) {
	original := len(p)
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			p = p[:room]
		}
		_, _ = l.buf.Write(p)
	}
	return original, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sshAuthMethods(password, privateKey, passphrase string) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if key := strings.TrimSpace(privateKey); key != "" {
		var (
			signer ssh.Signer
			err    error
		)
		if passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(key))
		}
		if err != nil {
			return nil, fmt.Errorf("私钥解析失败：%w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if password != "" {
		methods = append(methods, ssh.Password(password))
		methods = append(methods, ssh.KeyboardInteractive(func(_ string, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i, q := range questions {
				if strings.Contains(strings.ToLower(q), "password") || strings.Contains(strings.ToLower(q), "密码") {
					answers[i] = password
				}
			}
			return answers, nil
		}))
	}
	if len(methods) == 0 {
		return nil, fmt.Errorf("请填写 SSH 密码或私钥")
	}
	return methods, nil
}

// dialSSH connects to a user-supplied host for the one-off remote installer.
// Host key verification is intentionally skipped because the server has no
// prior trust record for a new device; credentials are sent over SSH only.
func dialSSH(host string, port int, username string, methods []ssh.AuthMethod) (*ssh.Client, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	cfg := &ssh.ClientConfig{
		User:            username,
		Auth:            methods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	}
	conn, err := net.DialTimeout("tcp", addr, 15*time.Second)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接 %s 失败：%w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH 握手失败：%w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

func runSSH(client *ssh.Client, command string, stdin []byte, timeout time.Duration) (string, error) {
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	out := &limitedOutput{max: maxSSHOutput}
	session.Stdout = out
	session.Stderr = out
	if stdin != nil {
		session.Stdin = bytes.NewReader(stdin)
	}
	if err := session.Start(command); err != nil {
		return out.buf.String(), err
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case err := <-done:
		return out.buf.String(), err
	case <-time.After(timeout):
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		return out.buf.String(), fmt.Errorf("SSH 命令超时")
	}
}

func sshOutputSnippet(out, secret string) string {
	text := strings.TrimSpace(out)
	if secret != "" {
		text = strings.ReplaceAll(text, secret, "******")
	}
	if len(text) > 400 {
		text = text[len(text)-400:]
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	return strings.Join(lines, "\n")
}

func detectLinuxArch(out string) (string, error) {
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if s := strings.TrimSpace(strings.ToLower(l)); s != "" {
			line = s
			break
		}
	}
	switch line {
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	case "i386", "i686", "x86":
		return "386", nil
	default:
		return "", fmt.Errorf("无法识别远程 Linux 架构：%s", line)
	}
}

// linuxInstallBinary returns the Linux agent binary to upload. It prefers the
// newer of the published release and a bundled binary placed in AGENT_UPDATE_DIR
// (whose version is recorded in a sibling .version file). The bundled fallback
// lets SSH installs work before the first auto-build or after a hotfix.
func (s *Server) linuxInstallBinary(arch string) ([]byte, string, error) {
	type candidate struct {
		data    []byte
		version string
	}
	var published *candidate
	if m, err := s.readManifestVersion("linux", arch, ""); err == nil && m != nil {
		path := filepath.Join(s.cfg.AgentUpdateDir, filepath.Base(m.Filename))
		if data, rerr := os.ReadFile(path); rerr == nil {
			if !validAgentBinary("linux", data) {
				return nil, "", fmt.Errorf("已发布 Linux 执行端文件损坏")
			}
			if m.SHA256 != "" {
				sum := sha256.Sum256(data)
				if !strings.EqualFold(hex.EncodeToString(sum[:]), m.SHA256) {
					return nil, "", fmt.Errorf("已发布 Linux 执行端 SHA-256 校验失败")
				}
			}
			published = &candidate{data: data, version: m.Version}
		}
	}
	var bundled *candidate
	bundledPath := filepath.Join(s.cfg.AgentUpdateDir, "bundled", "agentd-linux-"+arch)
	if data, err := os.ReadFile(bundledPath); err == nil {
		ver := ""
		if vb, verr := os.ReadFile(bundledPath + ".version"); verr == nil {
			ver = strings.TrimPrefix(strings.TrimSpace(string(vb)), "v")
		}
		if validAgentBinary("linux", data) {
			bundled = &candidate{data: data, version: ver}
		}
	}
	if published != nil && bundled != nil {
		if bundled.version != "" && compareVersions(bundled.version, published.version) >= 0 {
			return bundled.data, bundled.version, nil
		}
		return published.data, published.version, nil
	}
	if published != nil {
		return published.data, published.version, nil
	}
	if bundled != nil {
		return bundled.data, bundled.version, nil
	}
	return nil, "", fmt.Errorf("未找到 Linux/%s 执行端二进制：请先在设备管理页执行「自动构建新版客户端」", arch)
}

func wrapBase64(data []byte) []byte {
	raw := base64.StdEncoding.EncodeToString(data)
	var buf bytes.Buffer
	buf.Grow(len(raw) + len(raw)/76 + 2)
	for len(raw) > 76 {
		buf.WriteString(raw[:76])
		buf.WriteByte('\n')
		raw = raw[76:]
	}
	buf.WriteString(raw)
	buf.WriteByte('\n')
	return buf.Bytes()
}

// handleSSHInstallDevice provisions a Linux device over SSH: uploads the Linux
// agent, pairs it with a single-use code, installs systemd autostart and
// starts the daemon. The polling agent then registers itself normally.
func (s *Server) handleSSHInstallDevice(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	var req struct {
		DeviceName   string   `json:"device_name"`
		Host         string   `json:"host"`
		Port         int      `json:"port"`
		Username     string   `json:"username"`
		Password     string   `json:"password"`
		PrivateKey   string   `json:"private_key"`
		Passphrase   string   `json:"passphrase"`
		AllowedRoots []string `json:"allowed_roots"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.DeviceName = strings.TrimSpace(req.DeviceName)
	if req.DeviceName == "" {
		req.DeviceName = "Linux Server"
	}
	req.Host = strings.TrimSpace(req.Host)
	if req.Host == "" {
		writeError(w, http.StatusBadRequest, "请填写目标 Linux 主机地址")
		return
	}
	if strings.ContainsAny(req.Host, " \t\r\n/'\"") {
		writeError(w, http.StatusBadRequest, "主机地址格式无效")
		return
	}
	if req.Port == 0 {
		req.Port = 22
	}
	if req.Port < 1 || req.Port > 65535 {
		writeError(w, http.StatusBadRequest, "SSH 端口必须在 1-65535 之间")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" {
		writeError(w, http.StatusBadRequest, "请填写 SSH 用户名")
		return
	}
	methods, err := sshAuthMethods(req.Password, req.PrivateKey, req.Passphrase)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	roots := cleanRoots(req.AllowedRoots)
	if len(roots) == 0 {
		roots = []string{"*"}
	}

	client, err := dialSSH(req.Host, req.Port, req.Username, methods)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer client.Close()

	archOut, err := runSSH(client, "uname -m 2>/dev/null || uname -p", nil, 20*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("读取远程系统架构失败：%v %s", err, sshOutputSnippet(archOut, "")))
		return
	}
	arch, err := detectLinuxArch(archOut)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, agentVersion, err := s.linuxInstallBinary(arch)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	homeOut, err := runSSH(client, `printf '%s\n' "$HOME"`, nil, 15*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("读取远程用户目录失败：%v", err))
		return
	}
	home := strings.TrimSpace(homeOut)
	if !strings.HasPrefix(home, "/") {
		writeError(w, http.StatusBadGateway, "远程用户 HOME 目录无效")
		return
	}
	binDir := pathpkg.Join(home, ".local", "bin")
	remoteBin := pathpkg.Join(binDir, "remote-agent-agentd")

	// Upload the binary through stdin as base64 to avoid needing scp/sftp.
	uploadScript := fmt.Sprintf(`set -e
umask 077
mkdir -p %s
tmp=%s
trap 'rm -f "$tmp"' EXIT
base64 -d > "$tmp"
chmod 755 "$tmp"
mv -f "$tmp" %s
`, shellQuote(binDir), shellQuote(remoteBin+".tmp"), shellQuote(remoteBin))
	if out, err := runSSH(client, uploadScript, wrapBase64(data), 180*time.Second); err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("上传 Linux 执行端失败：%v %s", err, sshOutputSnippet(out, "")))
		return
	}

	baseURL := s.publicBaseURL(r)
	// Reuse an existing pairing on the same host+user when it belongs to this
	// server and the caller can manage the device. This makes re-running the SSH
	// installer an in-place upgrade/repair instead of creating duplicate devices.
	cfgOut, _ := runSSH(client, `cat "${XDG_CONFIG_HOME:-$HOME/.config}/remote-agent/agent.json" 2>/dev/null || true`, nil, 15*time.Second)
	remoteCfg := parseRemoteAgentConfig(cfgOut)
	deviceID := ""
	deviceName := req.DeviceName
	reused := false
	if remoteCfg.DeviceID != "" && sameBaseURL(remoteCfg.ServerURL, baseURL) {
		if existing, derr := s.store.GetDeviceByID(r.Context(), remoteCfg.DeviceID); derr == nil && existing != nil && existing.RevokedAt == 0 {
			if role, ok := s.store.GetUserDeviceRole(r.Context(), user, existing); ok && role.CanManage() {
				deviceID = existing.ID
				deviceName = existing.Name
				reused = true
			}
		}
	}

	if !reused {
		code, hash, err := auth.GeneratePairingCode()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		ttl := time.Duration(s.cfg.PairingTTLSec) * time.Second
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		expMS := time.Now().Add(ttl).UnixMilli()
		if err := s.store.CreatePairingCode(r.Context(), &store.PairingCode{
			CodeHash:     hash,
			OwnerID:      user.ID,
			DeviceName:   req.DeviceName,
			AllowedRoots: roots,
			ExpiresAt:    expMS,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		pairOut, err := runSSH(client, buildPairCommand(remoteBin, baseURL, code, req.DeviceName, roots), nil, 120*time.Second)
		if err != nil {
			writeError(w, http.StatusBadGateway, fmt.Sprintf("远程配对失败：%v %s", err, sshOutputSnippet(pairOut, code)))
			return
		}
		cfgOut, _ = runSSH(client, `cat "${XDG_CONFIG_HOME:-$HOME/.config}/remote-agent/agent.json" 2>/dev/null || true`, nil, 15*time.Second)
		deviceID = parseRemoteAgentConfig(cfgOut).DeviceID
	}

	// Stop any previous unmanaged instance before installing/restarting systemd
	// so the new binary is guaranteed to be the one running.
	_, _ = runSSH(client, remoteShellEnv()+`pkill -f '[r]emote-agent-agentd.* run' 2>/dev/null || true`, nil, 15*time.Second)

	autostart := true
	var warnings []string
	if out, err := runSSH(client, remoteShellEnv()+shellQuote(remoteBin)+" install-autostart", nil, 90*time.Second); err != nil {
		autostart = false
		warnings = append(warnings, "开机自启服务配置失败："+sshOutputSnippet(out, ""))
	}
	// Restart explicitly: `systemctl enable --now` is a no-op on an already
	// running unit and would leave the old binary in memory.
	serviceState := ""
	if autostart {
		out, rerr := runSSH(client, remoteShellEnv()+linuxRestartServiceCmd, nil, 60*time.Second)
		if rerr != nil {
			warnings = append(warnings, "重启自启服务失败："+sshOutputSnippet(out, ""))
		}
	}
	if !autostart || len(warnings) > 0 {
		// Fallback: background process detached from the SSH session.
		fallback := remoteShellEnv() + fmt.Sprintf("if command -v setsid >/dev/null 2>&1; then setsid %s run --no-tray >/dev/null 2>&1 </dev/null & else nohup %s run --no-tray >/dev/null 2>&1 </dev/null & fi; echo started",
			shellQuote(remoteBin), shellQuote(remoteBin))
		if fout, ferr := runSSH(client, fallback, nil, 30*time.Second); ferr != nil {
			warnings = append(warnings, "后台启动也失败："+sshOutputSnippet(fout, ""))
		}
	}
	serviceState, _ = runSSH(client, remoteShellEnv()+linuxServiceStateCmd, nil, 20*time.Second)
	serviceState = strings.TrimSpace(serviceState)

	// Confirm the daemon actually connects back instead of assuming a clean
	// `systemctl` exit means the client is online.
	online := false
	if deviceID != "" && s.hub != nil {
		deadline := time.Now().Add(sshOnlineWait())
		for {
			if s.hub.IsOnline(deviceID) {
				online = true
				break
			}
			if time.Now().After(deadline) {
				break
			}
			select {
			case <-r.Context().Done():
				break
			case <-time.After(400 * time.Millisecond):
			}
			if r.Context().Err() != nil {
				break
			}
		}
	}

	if !online {
		msg := "客户端已上传并启动，但在等待期内尚未连上服务端（当前仍为离线）"
		if serviceState != "" {
			msg += "，服务状态：" + sshOutputSnippet(serviceState, "")
		}
		if logTail, lerr := runSSH(client, remoteShellEnv()+linuxJournalTailCmd, nil, 15*time.Second); lerr == nil && strings.TrimSpace(logTail) != "" {
			msg += "；最近日志：" + sshOutputSnippet(logTail, "")
		}
		msg += "。可在目标主机执行 `journalctl -u remote-agent -n 50 --no-pager`（非 root 用户用 `journalctl --user -u remote-agent -n 50`）排查"
		warnings = append(warnings, msg)
	}

	warning := strings.Join(warnings, "\n")
	message := "Linux 客户端已安装、配对并成功连接上线"
	if !online {
		message = "Linux 客户端安装命令已执行，但设备暂未上线"
	}
	resp := map[string]any{
		"ok":            true,
		"device_id":     deviceID,
		"device_name":   deviceName,
		"host":          req.Host,
		"arch":          arch,
		"autostart":     autostart,
		"online":        online,
		"reused_device": reused,
		"service_state": serviceState,
		"message":       message,
	}
	if agentVersion != "" {
		resp["version"] = agentVersion
	}
	if warning != "" {
		resp["warning"] = warning
	}
	s.logger.Info("ssh-installed linux device", "name", deviceName, "device_id", deviceID, "host", req.Host, "arch", arch, "user", req.Username, "autostart", autostart, "online", online, "reused", reused, "by", user.Username)
	writeJSON(w, http.StatusOK, resp)
}

func quoteAll(parts []string) []string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = shellQuote(p)
	}
	return out
}

// sshOnlineWait is how long SSH installs wait for the daemon to connect back
// and register. Override with SSH_INSTALL_ONLINE_WAIT (e.g. "5s").
func sshOnlineWait() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("SSH_INSTALL_ONLINE_WAIT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= 0 && d <= time.Minute {
			return d
		}
	}
	return 12 * time.Second
}

const linuxRestartServiceCmd = `if [ "$(id -u)" = "0" ]; then systemctl daemon-reload && systemctl restart remote-agent.service; else systemctl --user restart remote-agent.service 2>/dev/null || sudo -n systemctl restart remote-agent.service; fi`

const linuxServiceStateCmd = `if [ "$(id -u)" = "0" ]; then printf 'systemd:%s\n' "$(systemctl is-active remote-agent.service 2>/dev/null || echo unknown)"; else st=$(systemctl --user is-active remote-agent.service 2>/dev/null || echo unknown); printf 'systemd-user:%s\n' "$st"; fi; printf 'procs:%s\n' "$(pgrep -f '[r]emote-agent-agentd.* run' 2>/dev/null | tr '\n' ' ' || true)"`

const linuxJournalTailCmd = `if [ "$(id -u)" = "0" ]; then journalctl -u remote-agent.service -n 8 --no-pager 2>/dev/null || true; else journalctl --user -u remote-agent.service -n 8 --no-pager 2>/dev/null || true; fi`

func remoteShellEnv() string {
	return `if [ -z "${XDG_RUNTIME_DIR:-}" ] && [ -d "/run/user/$(id -u)" ]; then export XDG_RUNTIME_DIR="/run/user/$(id -u)"; fi; `
}

func parseRemoteAgentConfig(raw string) struct {
	ServerURL string `json:"server_url"`
	DeviceID  string `json:"device_id"`
} {
	var cfg struct {
		ServerURL string `json:"server_url"`
		DeviceID  string `json:"device_id"`
	}
	trimmed := strings.TrimSpace(raw)
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		_ = json.Unmarshal([]byte(trimmed[start:end+1]), &cfg)
	}
	return cfg
}

func sameBaseURL(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

func buildPairCommand(bin, baseURL, code, name string, roots []string) string {
	parts := []string{bin, "pair", "--server", baseURL, "--code", code, "--name", name}
	if !(len(roots) == 1 && roots[0] == "*") {
		for _, rt := range roots {
			parts = append(parts, "--root", rt)
		}
	}
	return strings.Join(quoteAll(parts), " ")
}
