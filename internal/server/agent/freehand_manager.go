package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	fhassets "github.com/ethanfly/remote-agent/internal/server/agent/freehand"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/store"
)

const (
	EngineFreeHand = "freehand"
	EngineClassic  = "classic"

	TargetDevice  = "device"
	TargetSandbox = "sandbox"

	freeHandBridgeContainer = "ra-freehand-bridge"
	freeHandSessionPrefix   = "ra-fh-sbx-"
)

// NormalizeAgentEngine maps stored/requested engine names to canonical values.
// FreeHand is the default engine (empty string means FreeHand when enabled).
func NormalizeAgentEngine(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case EngineClassic, "go", "builtin", "legacy":
		return EngineClassic
	default:
		return EngineFreeHand
	}
}

// NormalizeBashTarget maps stored/requested bash target names to canonical values.
func NormalizeBashTarget(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), TargetSandbox) {
		return TargetSandbox
	}
	return TargetDevice
}

type freeHandActiveTurn struct {
	ctx          context.Context
	cancel       context.CancelFunc
	user         *store.User
	device       *store.Device
	session      *store.ChatSession
	runID        string
	execTarget   string
	contextToken string
	deviceCwd    string
	executed     atomic.Bool
	callbacks    sync.WaitGroup
}

type freeHandExecHandle struct {
	sessionID string
	cancel    context.CancelFunc
	onCancel  func()
}

// freeHandManager owns the embedded FreeHand Python bridge process (Docker or local Python),
// per-session sandbox containers, active turn registrations and short-lived context tokens.
type freeHandManager struct {
	coord       *Coordinator
	cfg         *config.Config
	rootDir     string
	dockerBin   string
	image       string
	container   string
	localPython string
	bridgeKey   string
	assetSHA    string
	port        int
	endpoint    atomic.Value // string; published only after a healthy startup
	ready       atomic.Bool

	ensureMu     sync.Mutex
	localCmd     *exec.Cmd
	bridgeClient *http.Client
	ctrlClient   *http.Client

	turnsMu sync.Mutex
	turns   map[string]*freeHandActiveTurn // session_id -> active turn
	tokens  map[string]string              // context token -> session_id
	execs   map[string]freeHandExecHandle  // exec req_id -> cancellation handle

	sbxMu sync.Mutex
}

func (c *Coordinator) freeHand() (*freeHandManager, error) {
	c.fhMu.Lock()
	defer c.fhMu.Unlock()
	if !c.cfg.FreeHandEnabled {
		return nil, errors.New("FreeHand 引擎未启用（FREEHAND_ENABLED=false）")
	}
	if c.fh != nil {
		return c.fh, nil
	}
	m, err := newFreeHandManager(c)
	if err != nil {
		return nil, err
	}
	c.fh = m
	return m, nil
}

func (c *Coordinator) peekFreeHand() *freeHandManager {
	c.fhMu.Lock()
	defer c.fhMu.Unlock()
	return c.fh
}

// DefaultAgentEngine returns the platform's default engine ("freehand" unless configured otherwise).
func (c *Coordinator) DefaultAgentEngine() string {
	if !c.cfg.FreeHandEnabled {
		return EngineClassic
	}
	return NormalizeAgentEngine(c.cfg.FreeHandDefaultEngine)
}

// FreeHandStatus reports lightweight availability info for /meta and UI badges.
func (c *Coordinator) FreeHandStatus(ctx context.Context) map[string]any {
	out := map[string]any{
		"enabled":        c.cfg.FreeHandEnabled,
		"default_engine": c.DefaultAgentEngine(),
		"engines":        []string{EngineFreeHand, EngineClassic},
		"bash_targets":   []string{TargetDevice, TargetSandbox},
		"running":        false,
	}
	if !c.cfg.FreeHandEnabled {
		out["reason"] = "disabled by FREEHAND_ENABLED"
		return out
	}
	m := c.peekFreeHand()
	if m == nil {
		// Report whether Docker or local Python is configured without spawning containers.
		if c.cfg.FreeHandLocalPython != "" {
			if p, err := exec.LookPath(c.cfg.FreeHandLocalPython); err == nil {
				out["runtime_mode"] = "local-python"
				out["runtime_bin"] = p
				out["available"] = true
			}
		} else {
			dockerBin := c.cfg.FreeHandDockerBin
			if p, err := exec.LookPath(dockerBin); err == nil {
				out["runtime_mode"] = "docker"
				out["runtime_bin"] = p
				out["available"] = true
			} else {
				out["available"] = false
				out["reason"] = "未找到 docker 命令，也未配置 FREEHAND_LOCAL_PYTHON"
			}
		}
		return out
	}
	out["available"] = m.ready.Load()
	out["runtime_mode"] = m.runtimeMode()
	out["running"] = m.ready.Load()
	m.turnsMu.Lock()
	out["active_turns"] = len(m.turns)
	m.turnsMu.Unlock()
	return out
}

func newFreeHandManager(c *Coordinator) (*freeHandManager, error) {
	rootDir := strings.TrimSpace(c.cfg.FreeHandDir)
	if rootDir == "" {
		rootDir = defaultFreeHandRootDir(c.cfg.DatabaseURL)
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(absRoot, "sessions"), 0700); err != nil {
		return nil, err
	}
	for _, name := range []string{"workspace", "exchange", "home", "trace"} {
		if err := os.MkdirAll(filepath.Join(absRoot, name), 0700); err != nil {
			return nil, err
		}
	}

	assetSHA, err := materializeFreeHandAssets(absRoot)
	if err != nil {
		return nil, fmt.Errorf("materialize freehand runtime: %w", err)
	}

	keyPath := filepath.Join(absRoot, ".bridge-key")
	var bridgeKey string
	if raw, err := os.ReadFile(keyPath); err == nil && len(strings.TrimSpace(string(raw))) >= 32 {
		bridgeKey = strings.TrimSpace(string(raw))
	} else {
		bridgeKey = randomHex(32)
		if err := writeFileAtomic(keyPath, []byte(bridgeKey+"\n"), 0600); err != nil {
			return nil, err
		}
	}

	image := strings.TrimSpace(c.cfg.FreeHandPythonImage)
	if image == "" {
		image = "python:3.12-slim"
	}
	container := strings.TrimSpace(os.Getenv("FREEHAND_CONTAINER_NAME"))
	if container == "" {
		container = freeHandBridgeContainer
	}
	dockerBin := strings.TrimSpace(c.cfg.FreeHandDockerBin)
	if dockerBin == "" {
		dockerBin = "docker"
	}

	proxyNilTransport := func() *http.Transport {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil // never route loopback bridge traffic through corporate HTTP proxies
		return tr
	}

	m := &freeHandManager{
		coord:       c,
		cfg:         c.cfg,
		rootDir:     absRoot,
		dockerBin:   dockerBin,
		image:       image,
		container:   container,
		localPython: strings.TrimSpace(c.cfg.FreeHandLocalPython),
		bridgeKey:   bridgeKey,
		assetSHA:    assetSHA,
		bridgeClient: &http.Client{
			Transport: proxyNilTransport(),
			// No client-wide timeout: turn lifetime is governed by the request context.
			Timeout: 0,
		},
		ctrlClient: &http.Client{
			Transport: proxyNilTransport(),
			Timeout:   5 * time.Second,
		},
		turns:  make(map[string]*freeHandActiveTurn),
		tokens: make(map[string]string),
		execs:  make(map[string]freeHandExecHandle),
	}
	return m, nil
}

func (m *freeHandManager) runtimeMode() string {
	if m.localPython != "" {
		return "local-python"
	}
	return "docker"
}

func (m *freeHandManager) url() string {
	u, _ := m.endpoint.Load().(string)
	return u
}

func defaultFreeHandRootDir(databaseURL string) string {
	u := strings.TrimSpace(databaseURL)
	if strings.HasPrefix(u, "sqlite://") {
		p := strings.TrimPrefix(u, "sqlite://")
		p = strings.TrimPrefix(p, "file:")
		if idx := strings.IndexByte(p, '?'); idx >= 0 {
			p = p[:idx]
		}
		if p != "" {
			if abs, err := filepath.Abs(p); err == nil {
				return filepath.Join(filepath.Dir(abs), "freehand")
			}
		}
	}
	if abs, err := filepath.Abs("./data/freehand"); err == nil {
		return abs
	}
	return "./data/freehand"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".tmp-fh-%d-%s", time.Now().UnixNano(), randomHex(4)))
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	_ = os.Chmod(tmp, mode)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func materializeFreeHandAssets(root string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fhassets.Assets, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || p == "assets.go" || p == "UPSTREAM.md" {
			return nil
		}
		if strings.Contains(p, "__pycache__") || strings.HasSuffix(p, ".pyc") {
			return nil
		}
		rel := filepath.FromSlash(p)
		dst := filepath.Join(root, rel)
		if !strings.HasPrefix(filepath.Clean(dst), filepath.Clean(root)+string(filepath.Separator)) {
			return fmt.Errorf("unsafe asset path %q", p)
		}
		raw, err := fhassets.Assets.ReadFile(p)
		if err != nil {
			return err
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(raw)
		h.Write([]byte{0})
		// Only rewrite when content differs to avoid unnecessary churn.
		if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, raw) {
			return nil
		}
		return writeFileAtomic(dst, raw, 0644)
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:24], nil
}

func (m *freeHandManager) healthy(ctx context.Context) bool {
	if m.port == 0 {
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(m.port)+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := m.ctrlClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var status struct {
		OK      bool   `json:"ok"`
		Version string `json:"freehand_version"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status) == nil && status.OK && status.Version != ""
}

func (m *freeHandManager) pickPort(preferred int) int {
	if preferred <= 0 || preferred > 65535 {
		preferred = 18097
	}
	for _, p := range []int{preferred, 0} {
		ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			addr := ln.Addr().(*net.TCPAddr)
			_ = ln.Close()
			return addr.Port
		}
	}
	return preferred
}

func (m *freeHandManager) docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, m.dockerBin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		return out.String(), fmt.Errorf("docker %s: %w (%s)", strings.Join(args[:min(3, len(args))], " "), err, msg)
	}
	return out.String(), nil
}

func (m *freeHandManager) ensureBridge(ctx context.Context) (err error) {
	m.ensureMu.Lock()
	defer m.ensureMu.Unlock()
	defer func() {
		if err == nil {
			m.endpoint.Store("http://127.0.0.1:" + strconv.Itoa(m.port))
		}
		m.ready.Store(err == nil)
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if m.localPython != "" {
		return m.ensureLocalBridge(ctx)
	}

	_, err = exec.LookPath(m.dockerBin)
	if err != nil {
		return fmt.Errorf("未找到 docker（%s）。请安装 Docker，或设置 FREEHAND_LOCAL_PYTHON 指向本机 Python 3.9+，或在输入框切换到经典引擎", m.dockerBin)
	}

	// Fast path: our container with matching asset fingerprint is running and bridge healthy.
	if out, err := m.docker(ctx, "inspect", "-f", `{{.State.Running}}|{{index .Config.Labels "ra.fh.assets"}}`, m.container); err == nil {
		parts := strings.Split(strings.TrimSpace(out), "|")
		if len(parts) == 2 && parts[0] == "true" && parts[1] == m.assetSHA && m.healthy(ctx) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.turnsMu.Lock()
		busy := len(m.turns) > 0
		m.turnsMu.Unlock()
		if busy {
			return errors.New("FreeHand 桥接暂时不可用，请在当前任务结束后重试")
		}
	}

	// Ensure image is available locally; pull if missing.
	if _, err := m.docker(ctx, "image", "inspect", m.image); err != nil {
		pullCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
		out, pullErr := m.docker(pullCtx, "pull", m.image)
		cancel()
		if pullErr != nil {
			return fmt.Errorf("拉取 FreeHand Python 镜像 %s 失败：%w（输出：%s）", m.image, pullErr, strings.TrimSpace(out))
		}
	}

	// Remove stale container with the same name (only if managed by us).
	if out, err := m.docker(ctx, "inspect", "-f", `{{index .Config.Labels "ra.fh.managed"}}`, m.container); err == nil {
		if strings.TrimSpace(out) != "1" {
			return fmt.Errorf("容器名 %s 已被非 FreeHand 管理的容器占用，请设置 FREEHAND_CONTAINER_NAME", m.container)
		}
		if _, err := m.docker(ctx, "rm", "-f", m.container); err != nil {
			return err
		}
	}

	m.port = m.pickPort(m.cfg.FreeHandBridgePort)

	uid, gid := hostUIDGID()
	args := []string{
		"run", "-d",
		"--name", m.container,
		"--label", "ra.fh.managed=1",
		"--label", "ra.fh.role=bridge",
		"--label", "ra.fh.assets=" + m.assetSHA,
		"--network", "host",
		"--restart", "unless-stopped",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", fmt.Sprintf("%d:%d", uid, gid),
		"-e", "HOME=/tmp",
		"-e", "LANG=C.UTF-8",
		"-e", "PYTHONIOENCODING=utf-8",
		"-e", "PYTHONDONTWRITEBYTECODE=1",
		"-e", "FREEHAND_BRIDGE_PORT=" + strconv.Itoa(m.port),
		"-e", "FREEHAND_BRIDGE_KEY_FILE=/fhdata/.bridge-key",
		"-e", "FREEHAND_CONTAINERIZED=1",
		"-e", "FREEHAND_HOME=/fhdata/home",
		"-v", m.rootDir + ":/fhdata:ro",
		"-v", filepath.Join(m.rootDir, "sessions") + ":/fhdata/sessions:rw",
		"-v", filepath.Join(m.rootDir, "trace") + ":/fhdata/trace:rw",
		"--tmpfs", "/fhdata/home:rw,nosuid,nodev,mode=1777",
		"-w", "/fhdata",
		m.image,
		"python3", "/fhdata/bridge/bridge_server.py",
	}
	if _, err := m.docker(ctx, args...); err != nil {
		return fmt.Errorf("启动 FreeHand 桥接容器失败：%w", err)
	}

	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if m.healthy(ctx) {
			slog.Info("freehand bridge ready", "port", m.port, "mode", "docker", "dir", m.rootDir)
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	logs, _ := m.docker(context.Background(), "logs", "--tail", "30", m.container)
	return fmt.Errorf("FreeHand 桥接服务启动超时。容器日志：%s", strings.TrimSpace(logs))
}

func (m *freeHandManager) ensureLocalBridge(ctx context.Context) error {
	if m.localCmd != nil && m.healthy(ctx) {
		return nil
	}
	if m.localCmd != nil && m.localCmd.Process != nil {
		_ = m.localCmd.Process.Kill()
		m.localCmd = nil
	}
	py, err := exec.LookPath(m.localPython)
	if err != nil {
		return fmt.Errorf("FREEHAND_LOCAL_PYTHON 不可用: %w", err)
	}
	m.port = m.pickPort(m.cfg.FreeHandBridgePort)

	logPath := filepath.Join(m.rootDir, "bridge-local.log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	cmd := exec.Command(py, filepath.Join(m.rootDir, "bridge", "bridge_server.py"))
	cmd.Dir = m.rootDir
	cmd.Env = append(os.Environ(),
		"FREEHAND_BRIDGE_PORT="+strconv.Itoa(m.port),
		"FREEHAND_BRIDGE_KEY="+m.bridgeKey,
		"FREEHAND_CONTAINERIZED=0",
		"FREEHAND_HOME="+filepath.Join(m.rootDir, "home"),
		"PYTHONIOENCODING=utf-8",
		"PYTHONDONTWRITEBYTECODE=1",
	)
	cmd.Stdout = lf
	cmd.Stderr = lf
	if err := cmd.Start(); err != nil {
		_ = lf.Close()
		return fmt.Errorf("启动本地 FreeHand 桥接进程失败: %w", err)
	}
	go func() {
		_ = cmd.Wait()
		_ = lf.Close()
	}()
	m.localCmd = cmd

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if m.healthy(ctx) {
			slog.Info("freehand bridge ready", "port", m.port, "mode", "local-python")
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("本地 FreeHand 桥接启动超时（详见 " + logPath + "）")
}

func (m *freeHandManager) sessionDir(sid string) string {
	return filepath.Join(m.rootDir, "sessions", sid)
}

func (m *freeHandManager) workspaceDir(sid string) string {
	return filepath.Join(m.rootDir, "workspace", sid)
}

func (m *freeHandManager) exchangeDir(sid string) string {
	return filepath.Join(m.rootDir, "exchange", sid)
}

var safeFreeHandID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

// Never mount the bridge's private session state or credentials into a sandbox.
func (m *freeHandManager) ensureSandbox(ctx context.Context, sid string) (string, error) {
	if !safeFreeHandID.MatchString(sid) {
		return "", errors.New("invalid session id for sandbox")
	}
	m.sbxMu.Lock()
	defer m.sbxMu.Unlock()

	sdir := m.exchangeDir(sid)
	wdir := m.workspaceDir(sid)
	if err := os.MkdirAll(sdir, 0700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(wdir, 0700); err != nil {
		return "", err
	}

	name := freeHandSessionPrefix + sid
	sbxNet := strings.TrimSpace(os.Getenv("FREEHAND_SANDBOX_NETWORK"))
	if sbxNet == "" {
		sbxNet = "none"
	}
	if sbxNet != "none" && sbxNet != "bridge" {
		return "", errors.New("invalid FREEHAND_SANDBOX_NETWORK")
	}
	mountSig := sha256.Sum256([]byte(sdir + "|" + sbxNet + "|" + m.image))
	mountLabel := hex.EncodeToString(mountSig[:6])

	uid, gid := hostUIDGID()
	if out, err := m.docker(ctx, "inspect", "-f", `{{.State.Running}}|{{index .Config.Labels "ra.fh.managed"}}|{{index .Config.Labels "ra.fh.mount"}}`, name); err == nil {
		parts := strings.Split(strings.TrimSpace(out), "|")
		if len(parts) == 3 && parts[1] == "1" {
			if parts[2] == mountLabel {
				if parts[0] == "true" {
					return name, nil
				}
				if _, err := m.docker(ctx, "start", name); err == nil {
					return name, nil
				}
			}
			_, _ = m.docker(context.Background(), "rm", "-f", name)
		} else {
			return "", fmt.Errorf("沙箱容器名 %s 被非托管容器占用", name)
		}
	}

	sContPath := "/fhdata/sessions/" + sid
	wContPath := "/fhdata/workspace/" + sid
	args := []string{
		"run", "-d",
		"--name", name,
		"--label", "ra.fh.managed=1",
		"--label", "ra.fh.role=sandbox",
		"--label", "ra.fh.session=" + sid,
		"--label", "ra.fh.mount=" + mountLabel,
		"--network", sbxNet,
		"--user", fmt.Sprintf("%d:%d", uid, gid),
		"--security-opt", "no-new-privileges",
		"--cap-drop", "ALL", "--memory", "768m", "--cpus", "1",
		"--pids-limit", "512",
		"-e", "HOME=/tmp",
		"-e", "USER=sandbox",
		"-e", "LOGNAME=sandbox",
		"-e", "LANG=C.UTF-8",
		"-e", "PYTHONIOENCODING=utf-8",
		"-e", "PYTHONDONTWRITEBYTECODE=1",
		"-v", sdir + ":" + sContPath + ":rw",
		"-v", wdir + ":" + wContPath + ":rw",
		"-w", wContPath,
		m.image,
		"python3", "-c", "import time\nwhile True:\n    time.sleep(3600)\n",
	}
	if _, err := m.docker(ctx, args...); err != nil {
		return "", fmt.Errorf("启动沙箱容器失败：%w", err)
	}
	return name, nil
}

func (m *freeHandManager) cleanupSession(sid string) {
	if m == nil || !safeFreeHandID.MatchString(sid) {
		return
	}
	// Cancel any active turn/exec for this session.
	m.turnsMu.Lock()
	if t := m.turns[sid]; t != nil {
		t.cancel()
	}
	for _, h := range m.execs {
		if h.sessionID == sid {
			h.cancel()
			if h.onCancel != nil {
				h.onCancel()
			}
		}
	}
	m.turnsMu.Unlock()

	name := freeHandSessionPrefix + sid
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m.sbxMu.Lock()
	defer m.sbxMu.Unlock()
	if label, err := m.docker(ctx, "inspect", "-f", `{{index .Config.Labels "ra.fh.session"}}`, name); err == nil && strings.TrimSpace(label) == sid {
		_, _ = m.docker(ctx, "rm", "-f", name)
	}

	_ = os.RemoveAll(m.exchangeDir(sid))
	_ = os.RemoveAll(filepath.Join(m.rootDir, "trace", sid))
	_ = os.RemoveAll(m.sessionDir(sid))
	_ = os.RemoveAll(m.workspaceDir(sid))
}

// registerTurn registers a FreeHand turn so bridge exec callbacks can find its user/device/policy context.
func (m *freeHandManager) registerTurn(parentCtx context.Context, user *store.User, device *store.Device, session *store.ChatSession, execTarget, deviceCwd string) (context.Context, *freeHandActiveTurn, error) {
	ctx, cancel := context.WithCancel(parentCtx)
	runID := randomHex(16)
	token := randomHex(32)
	turn := &freeHandActiveTurn{
		ctx:          ctx,
		cancel:       cancel,
		user:         user,
		device:       device,
		session:      session,
		runID:        runID,
		execTarget:   execTarget,
		contextToken: token,
		deviceCwd:    deviceCwd,
	}
	m.turnsMu.Lock()
	if old := m.turns[session.ID]; old != nil {
		m.turnsMu.Unlock()
		cancel()
		return nil, nil, errors.New("当前会话已有正在运行的 FreeHand 任务")
	}
	m.turns[session.ID] = turn
	m.tokens[token] = session.ID
	m.turnsMu.Unlock()

	return ctx, turn, nil
}

func (m *freeHandManager) unregisterTurn(sessionID string, turn *freeHandActiveTurn) {
	m.turnsMu.Lock()
	if cur := m.turns[sessionID]; cur == turn {
		delete(m.turns, sessionID)
	}
	if turn.contextToken != "" {
		delete(m.tokens, turn.contextToken)
	}
	m.turnsMu.Unlock()
	turn.cancel()
	turn.callbacks.Wait()
}

func (m *freeHandManager) activeTurn(sessionID string) *freeHandActiveTurn {
	m.turnsMu.Lock()
	defer m.turnsMu.Unlock()
	return m.turns[sessionID]
}

func (m *freeHandManager) acquireContext(token string) (*freeHandActiveTurn, bool) {
	m.turnsMu.Lock()
	defer m.turnsMu.Unlock()
	turn := m.turns[m.tokens[token]]
	if turn == nil || token == "" || turn.contextToken != token || turn.ctx.Err() != nil {
		return nil, false
	}
	turn.callbacks.Add(1)
	return turn, true
}

func (m *freeHandManager) addExec(id string, handle freeHandExecHandle) {
	m.turnsMu.Lock()
	m.execs[id] = handle
	m.turnsMu.Unlock()
}

func (m *freeHandManager) removeExec(id string) {
	m.turnsMu.Lock()
	delete(m.execs, id)
	m.turnsMu.Unlock()
}

func (m *freeHandManager) cancelExec(id string) bool {
	m.turnsMu.Lock()
	h, ok := m.execs[id]
	m.turnsMu.Unlock()
	if !ok {
		return false
	}
	h.cancel()
	if h.onCancel != nil {
		h.onCancel()
	}
	return true
}

// cancelTurnOnBridge tells the Python bridge to set FreeHand's internal cancel event.
func (m *freeHandManager) cancelTurnOnBridge(sessionID, runID string) {
	if m.url() == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{"session_id": sessionID, "run_id": runID})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url()+"/cancel", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FreeHand-Bridge-Key", m.bridgeKey)
	resp, err := m.ctrlClient.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

type bridgeSteerHTTPError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *bridgeSteerHTTPError) Error() string {
	return fmt.Sprintf("bridge steer HTTP %d: %s", e.StatusCode, e.Message)
}

type bridgeSteerResponse struct {
	OK       bool   `json:"ok"`
	Queued   bool   `json:"queued"`
	Status   string `json:"status"`
	Removed  bool   `json:"removed"`
	Inactive bool   `json:"inactive"`
	Cleared  bool   `json:"cleared"`
}

// steerOnBridge calls the bridge /steer control endpoint. Unlike /turn it uses the
// short-timeout control client and runs on its own HTTP handler thread in Python.
func (m *freeHandManager) steerOnBridge(ctx context.Context, payload map[string]any) (*bridgeSteerResponse, error) {
	if m == nil || m.url() == "" {
		return nil, errors.New("freehand bridge not ready")
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url()+"/steer", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FreeHand-Bridge-Key", m.bridgeKey)
	client := m.ctrlClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		he := &bridgeSteerHTTPError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(raw))}
		var er struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &er) == nil {
			he.Code = er.Code
			if er.Error != "" {
				he.Message = er.Error
			}
		}
		return nil, he
	}
	out := &bridgeSteerResponse{}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, err
	}
	return out, nil
}

// BridgeKeyForInternalHandler authenticates callbacks coming from the Python bridge.
func (c *Coordinator) BridgeKeyForInternalHandler(provided string) bool {
	m := c.peekFreeHand()
	if m == nil || m.bridgeKey == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(m.bridgeKey), []byte(provided)) == 1
}

// ReadFreeHandContext returns the raw transcript.json bytes for a valid active-turn context token.
func (c *Coordinator) ReadFreeHandContext(token string) ([]byte, error) {
	m := c.peekFreeHand()
	if m == nil {
		return nil, errors.New("FreeHand 未运行")
	}
	turn, ok := m.acquireContext(token)
	if !ok {
		return nil, errors.New("上下文访问令牌无效或已过期")
	}
	defer turn.callbacks.Done()
	sid := turn.session.ID
	p := filepath.Join(m.sessionDir(sid), "transcript.json")
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return []byte(`{"items":[]}`), nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 16*1024*1024 {
		return nil, errors.New("transcript too large")
	}
	return raw, nil
}

// WriteFreeHandContext atomically replaces transcript.json for a valid active-turn context token.
func (c *Coordinator) WriteFreeHandContext(token string, raw []byte) (int, error) {
	m := c.peekFreeHand()
	if m == nil {
		return 0, errors.New("FreeHand 未运行")
	}
	turn, ok := m.acquireContext(token)
	if !ok {
		return 0, errors.New("上下文访问令牌无效或已过期")
	}
	defer turn.callbacks.Done()
	sid := turn.session.ID
	if len(raw) == 0 || len(raw) > 16*1024*1024 {
		return 0, errors.New("请求体大小必须在 1B 到 16MB 之间")
	}
	var doc struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Items == nil {
		return 0, errors.New(`JSON 格式必须是 {"items": [...]} 且 items 为数组`)
	}
	compact, err := json.Marshal(map[string]any{"items": doc.Items})
	if err != nil {
		return 0, err
	}
	p := filepath.Join(m.sessionDir(sid), "transcript.json")
	if err := writeFileAtomic(p, compact, 0600); err != nil {
		return 0, err
	}
	return len(doc.Items), nil
}

// HandleFreeHandExec executes a bash command requested by the FreeHand Python bridge.
func (c *Coordinator) HandleFreeHandExec(parentCtx context.Context, body []byte) map[string]any {
	m, err := c.freeHand()
	if err != nil {
		return map[string]any{"ok": false, "exit_code": 1, "output": "FreeHand bridge not available: " + err.Error()}
	}
	var req struct {
		ReqID       string `json:"req_id"`
		RunID       string `json:"run_id"`
		SessionID   string `json:"session_id"`
		Command     string `json:"command"`
		Workdir     string `json:"workdir"`
		Description string `json:"description"`
		TimeoutS    int    `json:"timeout_s"`
		ExecTarget  string `json:"exec_target"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return map[string]any{"ok": false, "exit_code": 1, "output": "invalid exec payload: " + err.Error()}
	}
	m.turnsMu.Lock()
	turn := m.turns[req.SessionID]
	if turn == nil || turn.runID != req.RunID || turn.execTarget != req.ExecTarget || turn.ctx.Err() != nil {
		m.turnsMu.Unlock()
		return map[string]any{"ok": false, "exit_code": 1, "output": "no active FreeHand turn for this session (it may have been cancelled)"}
	}
	turn.callbacks.Add(1)
	m.turnsMu.Unlock()
	defer turn.callbacks.Done()
	turn.executed.Store(true)
	execCtx, cancel := context.WithCancel(turn.ctx)
	go func() {
		select {
		case <-parentCtx.Done():
			cancel()
		case <-execCtx.Done():
		}
	}()
	reqID := strings.TrimSpace(req.ReqID)
	if reqID == "" || len(reqID) > 64 {
		reqID = randomHex(16)
	}
	callID := "call_fh" + randomHex(10)
	handle := freeHandExecHandle{sessionID: req.SessionID, cancel: cancel}
	if req.ExecTarget != TargetSandbox {
		handle.onCancel = func() { c.CancelCall(callID) }
	}
	m.addExec(reqID, handle)
	defer func() {
		m.removeExec(reqID)
		cancel()
	}()

	timeoutS := req.TimeoutS
	if timeoutS < 1 {
		timeoutS = 120
	}
	policy := turn.device.Policy.Normalize()
	timedOutCap := false
	if timeoutS > policy.MaxCommandTimeoutSec {
		timeoutS = policy.MaxCommandTimeoutSec
		timedOutCap = true
	}

	if req.ExecTarget == TargetSandbox {
		res := c.runFreeHandSandboxBash(execCtx, turn, req.Command, req.Workdir, timeoutS, callID)
		if timedOutCap {
			res["note"] = appendNote(asString(res["note"]), fmt.Sprintf("timeout capped to %ds by device policy", policy.MaxCommandTimeoutSec))
		}
		return res
	}
	device, err := c.store.GetDeviceByID(execCtx, turn.device.ID)
	if err != nil || device.RevokedAt != 0 || device.Status == "revoked" || device.Paused {
		return map[string]any{"ok": false, "exit_code": 1, "output": "device unavailable"}
	}
	if role, ok := c.store.GetUserDeviceRole(execCtx, turn.user, device); !ok || !role.CanOperate() {
		return map[string]any{"ok": false, "exit_code": 1, "output": "operator role required"}
	}
	return c.runFreeHandDeviceBash(execCtx, turn, req.Command, turn.deviceCwd, timeoutS, callID, timedOutCap, policy.MaxCommandTimeoutSec)
}

// CancelFreeHandExec cancels a single in-flight bridge bash request (idempotent).
func (c *Coordinator) CancelFreeHandExec(reqID string) bool {
	m := c.peekFreeHand()
	if m == nil || reqID == "" {
		return false
	}
	return m.cancelExec(reqID)
}

// CleanupFreeHandSession removes session runtime state and sandbox container when a chat session is deleted.
func (c *Coordinator) CleanupFreeHandSession(sessionID string) {
	if m := c.peekFreeHand(); m != nil {
		go m.cleanupSession(sessionID)
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func appendNote(a, b string) string {
	if strings.TrimSpace(b) == "" {
		return a
	}
	if strings.TrimSpace(a) == "" {
		return b
	}
	return a + "; " + b
}
