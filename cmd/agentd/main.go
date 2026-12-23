package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/autostart"
	"github.com/ethanfly/remote-agent/internal/agent/bootstrap"
	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/cred"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/agent/tray"
	"github.com/ethanfly/remote-agent/internal/agent/updater"
	"github.com/ethanfly/remote-agent/internal/agent/winenv"
	"github.com/ethanfly/remote-agent/internal/agent/wsclient"
	"github.com/ethanfly/remote-agent/proto"
)

var Version = "1.0.0"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	updater.CleanupOld()

	if len(os.Args) < 2 {
		// Check whether this executable is a downloaded one-click paired installer.
		if exePath, err := os.Executable(); err == nil {
			if embedded, cleanSize, rErr := bootstrap.ReadFromFile(exePath); rErr == nil && embedded != nil {
				runSelfInstall(exePath, cleanSize, embedded)
				return
			}
		}
		runCmd(nil)
		return
	}

	sub := os.Args[1]
	args := os.Args[2:]
	attachConsoleForCLI(sub)
	switch sub {
	case "pair":
		pairCmd(args)
	case "run":
		runCmd(args)
	case "status":
		statusCmd(args)
	case "unpair":
		unpairCmd(args)
	case "update":
		updateCmd(args)
	case "install-autostart":
		installAutostartCmd(args)
	case "uninstall-autostart":
		uninstallAutostartCmd()
	case "version":
		fmt.Printf("agentd %s (%s/%s, protocol %s)\n", Version, runtime.GOOS, runtime.GOARCH, proto.ProtocolVersion)
	default:
		fmt.Fprintf(os.Stderr, "Usage: agentd <pair|run|status|unpair|update|install-autostart|uninstall-autostart|version> [flags]\n")
		os.Exit(1)
	}
}

func credName(deviceID string) string {
	return "device-" + deviceID
}

func pairCmd(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	serverURL := fs.String("server", "", "Control-plane server URL (e.g. https://agent.example.com)")
	code := fs.String("code", "", "6-character one-time pairing code")
	name := fs.String("name", "", "Friendly device name (optional)")
	cfgPath := fs.String("config", "", "Config file path (optional)")
	var roots multiFlag
	fs.Var(&roots, "root", "Allowed workspace directory (repeatable)")
	_ = fs.Parse(args)

	if strings.TrimSpace(*serverURL) == "" || strings.TrimSpace(*code) == "" {
		fmt.Fprintln(os.Stderr, "Error: --server and --code are required")
		os.Exit(1)
	}
	hostname, _ := os.Hostname()
	if *name == "" {
		*name = hostname
	}
	rootsInput := []string(roots)
	if len(rootsInput) == 0 {
		rootsInput = []string{}
	}
	g := guard.New(rootsInput, proto.DefaultDevicePolicy())
	ex := executor.New(g)

	body, _ := json.Marshal(map[string]any{
		"code":          strings.ToUpper(strings.TrimSpace(*code)),
		"name":          *name,
		"hostname":      hostname,
		"os":            runtime.GOOS,
		"arch":          runtime.GOARCH,
		"version":       Version,
		"shell":         ex.Shell().Name,
		"allowed_roots": g.Roots(),
	})

	base := config.NormalizeHTTPURL(*serverURL)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Post(base+"/api/v1/devices/pair", "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Pairing request failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var er struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&er)
		fmt.Fprintf(os.Stderr, "Pairing failed (%d): %s\n", resp.StatusCode, er.Error)
		os.Exit(1)
	}
	var out struct {
		DeviceID     string   `json:"device_id"`
		DeviceName   string   `json:"device_name"`
		DeviceToken  string   `json:"device_token"`
		AllowedRoots []string `json:"allowed_roots"`
		UpdatePubKey string   `json:"update_pubkey"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		fmt.Fprintf(os.Stderr, "Invalid server response: %v\n", err)
		os.Exit(1)
	}

	if err := cred.Save(credName(out.DeviceID), out.DeviceToken); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to store token in OS credential vault: %v\n", err)
		os.Exit(1)
	}
	finalRoots := g.Roots()
	if len(out.AllowedRoots) > 0 && len(roots) == 0 {
		finalRoots = out.AllowedRoots
	}
	if len(finalRoots) == 0 {
		finalRoots = []string{"*"}
	}
	cfg := &config.Config{
		ServerURL:    base,
		DeviceID:     out.DeviceID,
		DeviceName:   out.DeviceName,
		AllowedRoots: finalRoots,
		UpdatePubKey: out.UpdatePubKey,
	}
	if err := config.Save(*cfgPath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to save config: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Paired successfully!\n  Device: %s (%s)\n  Server: %s\n  Roots:  %v\nToken saved securely in OS credential manager.\nRun 'agentd run' to connect.\n",
		cfg.DeviceName, cfg.DeviceID, cfg.ServerURL, cfg.AllowedRoots)
}

func runCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	noTray := fs.Bool("no-tray", false, "Run headless without system tray icon")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Agent is not paired yet (%v). Run 'agentd pair --server ... --code ...' first.\n", err)
		os.Exit(1)
	}
	token, err := cred.Load(credName(cfg.DeviceID))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Device token not found in credential store (%v). Re-pair with 'agentd pair'.\n", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	g := guard.New(cfg.AllowedRoots, proto.DefaultDevicePolicy())
	ex := executor.New(g)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var tr *tray.Tray
	var ws *wsclient.Client

	// Self-update orchestration: pushes from the server, a startup check, and a
	// slow periodic poll all funnel through checkAndUpdate, which never overlaps.
	var updating atomic.Bool
	checkAndUpdate := func(reason string) {
		if !updating.CompareAndSwap(false, true) {
			logger.Info("update already in progress; ignoring", "reason", reason)
			return
		}
		defer updating.Store(false)
		m, err := updater.FetchManifest(context.Background(), cfg.ServerURL, Version)
		if err != nil {
			logger.Warn("agent update check failed", "reason", reason, "err", err)
			return
		}
		if m == nil {
			logger.Info("agent is up to date", "version", Version, "reason", reason)
			return
		}
		if cfg.LastUpdateSHA == m.SHA256 {
			logger.Warn("published release already applied but binary version still differs; skipping to avoid update loop",
				"running", Version, "published", m.Version)
			return
		}
		if cfg.UpdatePubKey == "" {
			logger.Warn("ignoring agent update: no update_pubkey pinned for this device", "published", m.Version)
			return
		}
		logger.Info("applying agent update", "from", Version, "to", m.Version, "reason", reason)
		if tr != nil {
			tr.Notify("Remote Agent 正在更新", fmt.Sprintf("正在更新到 v%s（%s）", m.Version, reason), false)
		}
		restartArgs := os.Args[1:]
		if len(restartArgs) == 0 {
			restartArgs = []string{"run"}
		}
		if err := updater.Apply(context.Background(), cfg.ServerURL, m, cfg.UpdatePubKey, restartArgs); err != nil {
			logger.Error("agent update failed", "err", err)
			if tr != nil {
				tr.Notify("Remote Agent 更新失败", err.Error(), true)
			}
			return
		}
		cfg.LastUpdateSHA = m.SHA256
		_ = config.Save(*cfgPath, cfg)
		logger.Info("agent updated; new process launched, exiting", "version", m.Version)
		stop()
	}

	go func() {
		select {
		case <-time.After(45 * time.Second):
		case <-ctx.Done():
			return
		}
		checkAndUpdate("startup check")
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkAndUpdate("periodic check")
			}
		}
	}()

	var captureNoticeMu sync.Mutex
	var lastCaptureNotice time.Time

	hooks := wsclient.Hooks{
		OnStatusChange: func(status string, paused bool) {
			if tr != nil {
				tr.SetStatus(status, paused)
			}
		},
		OnApprovalNotify: func(a proto.ApprovalNotifyPayload) {
			if tr != nil {
				tr.NotifyApproval(a)
			}
		},
		OnApprovalResolved: func(a proto.ApprovalResolvedPayload) {
			if tr != nil {
				tr.ResolveApproval(a.ApprovalID)
			}
		},
		OnRevoked: func(reason string) {
			logger.Error("device revoked by server; removing local token", "reason", reason)
			_ = cred.Delete(credName(cfg.DeviceID))
			if tr != nil {
				tr.Stop()
			}
			stop()
		},
		OnRegistered: func(reg proto.RegisteredPayload) {
			// Devices paired before the server had an update key adopt it once, over
			// the authenticated WSS channel that already carries every tool call.
			if cfg.UpdatePubKey == "" && reg.UpdatePubKey != "" {
				cfg.UpdatePubKey = reg.UpdatePubKey
				if err := config.Save(*cfgPath, cfg); err != nil {
					logger.Warn("failed to persist update_pubkey", "err", err)
				} else {
					logger.Info("pinned update public key from server")
				}
			}
		},
		OnUpdateNotify: func(u proto.UpdateNotifyPayload) {
			checkAndUpdate("pushed by " + u.By)
		},
		OnScreenCapture: func(call proto.ToolCallPayload) {
			if tr == nil {
				return
			}
			captureNoticeMu.Lock()
			quiet := time.Since(lastCaptureNotice) < 2*time.Minute
			if !quiet {
				lastCaptureNotice = time.Now()
			}
			captureNoticeMu.Unlock()
			if quiet {
				return
			}
			by := call.RequestedBy
			if by == "" {
				by = "remote operator"
			}
			tr.Notify("Remote Agent 屏幕预览", fmt.Sprintf("%s 正在查看此设备的屏幕画面。", by), false)
		},
		ConfirmLocal: func(call proto.ToolCallPayload, risk proto.RiskLevel, reason string) bool {
			if tr == nil || *noTray {
				return false
			}
			body := fmt.Sprintf("Direct high-risk call arrived!\nTool: %s\nRisk: %s\nReason: %s\n\nArgs:\n%s\n\nAllow execution?", call.Tool, risk, reason, string(call.Args))
			return tr.PromptSync("Remote Agent - Local Confirmation", body)
		},
	}

	ws = wsclient.New(cfg, token, Version, g, ex, hooks, logger)

	if *noTray {
		logger.Info("agentd starting (headless)", "device", cfg.DeviceName, "server", cfg.ServerURL, "roots", g.Roots())
		if err := ws.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("agent exited with error", "err", err)
			os.Exit(1)
		}
		return
	}

	tr = tray.New(tray.Callbacks{
		OnTogglePause: func() {
			ws.SetPaused(!ws.IsPaused())
		},
		IsPaused: func() bool {
			return ws.IsPaused()
		},
		OnDecision: func(approvalID, callID string, approved bool) {
			if err := ws.SendApprovalDecision(approvalID, callID, approved, "decided on desktop tray"); err != nil {
				logger.Warn("failed to send tray decision", "err", err)
			}
		},
		OnQuit: func() {
			stop()
		},
	})

	go func() {
		_ = ws.Run(ctx)
		tr.Stop()
	}()

	logger.Info("agentd starting with tray", "device", cfg.DeviceName, "server", cfg.ServerURL, "roots", g.Roots())
	if err := tr.Run(); err != nil {
		logger.Warn("tray exited", "err", err)
		<-ctx.Done()
	}
}

func statusCmd(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	_ = fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Printf("Status: not paired (%v)\n", err)
		return
	}
	_, tokErr := cred.Load(credName(cfg.DeviceID))
	fmt.Printf("Device:  %s (%s)\nServer:  %s\nRoots:   %v\nToken:   %s\nVersion: %s\n",
		cfg.DeviceName, cfg.DeviceID, cfg.ServerURL, cfg.AllowedRoots,
		map[bool]string{true: "present in credential vault", false: "MISSING"}[tokErr == nil],
		Version,
	)
}

func unpairCmd(args []string) {
	fs := flag.NewFlagSet("unpair", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	_ = fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err == nil {
		_ = cred.Delete(credName(cfg.DeviceID))
	}
	p := *cfgPath
	if p == "" {
		p, _ = config.DefaultPath()
	}
	_ = os.Remove(p)
	fmt.Println("Local pairing cleared.")
}

func updateCmd(args []string) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	pubkey := fs.String("pubkey", "", "Override Ed25519 update public key (hex)")
	_ = fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot load config: %v\n", err)
		os.Exit(1)
	}
	pk := cfg.UpdatePubKey
	if *pubkey != "" {
		pk = *pubkey
	}
	updated, ver, err := updater.CheckAndApply(context.Background(), cfg.ServerURL, Version, pk, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Update failed: %v\n", err)
		os.Exit(1)
	}
	if !updated {
		fmt.Printf("Already up to date (%s).\n", ver)
		return
	}
	fmt.Printf("Updated to %s. Restart agentd to run the new version.\n", ver)
}

func installAutostartCmd(args []string) {
	fs := flag.NewFlagSet("install-autostart", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	_ = fs.Parse(args)
	if err := autostart.Install(*cfgPath); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to install autostart: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Autostart scheduled task 'RemoteAgentDaemon' installed for current user logon.")
}

func uninstallAutostartCmd() {
	if err := autostart.Uninstall(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to uninstall autostart: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Autostart scheduled task removed.")
}

func defaultInstallDir() string {
	if runtime.GOOS == "windows" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "Programs", "remote-agent")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "bin", "remote-agent")
	}
	return "."
}

// runSelfInstall executes when a user double-clicks a pre-configured paired
// agentd setup executable downloaded from the web panel:
//  1. Copies clean agentd.exe (without pairing trailer) to install dir
//  2. Adds install dir to user PATH (and broadcasts WM_SETTINGCHANGE)
//  3. Pairs with control-plane server using embedded pairing code & roots
//  4. Installs silent background logon autostart (wscript.exe //B, no console flash)
//  5. Starts daemon silently in background immediately and pops confirmation
func runSelfInstall(selfExe string, cleanSize int64, embedded *bootstrap.EmbeddedConfig) {
	fail := func(step string, err error) {
		msg := fmt.Sprintf("%s 失败：\n%v\n\n如果配对码已过期或已使用，请在网页重新生成并下载。", step, err)
		fmt.Fprintln(os.Stderr, msg)
		winenv.NotifyPopup("Remote Agent 安装失败", msg, true)
		os.Exit(1)
	}

	installDir := defaultInstallDir()
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		fail("创建安装目录", err)
	}
	exeName := "agentd"
	if runtime.GOOS == "windows" {
		exeName = "agentd.exe"
	}
	destExe := filepath.Join(installDir, exeName)

	// If an older agentd.exe is running/locked, rename it out of the way first.
	if _, err := os.Stat(destExe); err == nil {
		_ = os.Remove(destExe + ".old")
		_ = os.Rename(destExe, destExe+".old")
	}
	if err := bootstrap.CopyCleanExecutable(selfExe, destExe, cleanSize); err != nil {
		fail("复制执行程序", err)
	}

	pathAdded, pathErr := winenv.EnsureUserPath(installDir)

	hostname, _ := os.Hostname()
	devName := strings.TrimSpace(embedded.DeviceName)
	if devName == "" {
		devName = hostname
	}
	roots := embedded.AllowedRoots
	if len(roots) == 0 {
		roots = []string{"*"}
	}
	g := guard.New(roots, proto.DefaultDevicePolicy())
	ex := executor.New(g)

	body, _ := json.Marshal(map[string]any{
		"code":          strings.ToUpper(strings.TrimSpace(embedded.Code)),
		"name":          devName,
		"hostname":      hostname,
		"os":            runtime.GOOS,
		"arch":          runtime.GOARCH,
		"version":       Version,
		"shell":         ex.Shell().Name,
		"allowed_roots": g.Roots(),
	})
	base := config.NormalizeHTTPURL(embedded.ServerURL)
	resp, err := (&http.Client{Timeout: 25 * time.Second}).Post(base+"/api/v1/devices/pair", "application/json", bytes.NewReader(body))
	if err != nil {
		fail("连接服务端配对", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var er struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&er)
		fail("服务端配对校验", fmt.Errorf("HTTP %d: %s", resp.StatusCode, er.Error))
	}
	var out struct {
		DeviceID     string   `json:"device_id"`
		DeviceName   string   `json:"device_name"`
		DeviceToken  string   `json:"device_token"`
		AllowedRoots []string `json:"allowed_roots"`
		UpdatePubKey string   `json:"update_pubkey"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		fail("解析服务端响应", err)
	}
	if err := cred.Save(credName(out.DeviceID), out.DeviceToken); err != nil {
		fail("保存安全凭据", err)
	}
	finalRoots := out.AllowedRoots
	if len(finalRoots) == 0 {
		finalRoots = g.Roots()
	}
	cfg := &config.Config{
		ServerURL:    base,
		DeviceID:     out.DeviceID,
		DeviceName:   out.DeviceName,
		AllowedRoots: finalRoots,
		UpdatePubKey: out.UpdatePubKey,
	}
	if err := config.Save("", cfg); err != nil {
		fail("写入配置", err)
	}

	autostartMsg := "已开启开机后台静默自启"
	if err := autostart.InstallForBinary(destExe, ""); err != nil {
		autostartMsg = "开机自启配置失败：" + err.Error()
	}
	if err := autostart.LaunchSilent(destExe, ""); err != nil {
		fail("后台启动执行端", err)
	}

	pathMsg := "已在用户 PATH 中"
	if pathErr != nil {
		pathMsg = "写入 PATH 失败：" + pathErr.Error()
	} else if pathAdded {
		pathMsg = "已写入用户 PATH（新终端可直接使用 agentd）"
	}

	summary := fmt.Sprintf(
		"Remote Agent 安装并连接成功！\n\n设备名称：%s\n设备编号：%s\n服务端：%s\n允许目录：%s\n安装路径：%s\n环境变量：%s\n自启状态：%s\n\n程序已在后台静默运行，请在系统托盘查看状态。",
		cfg.DeviceName, cfg.DeviceID, cfg.ServerURL, strings.Join(cfg.AllowedRoots, ", "),
		destExe, pathMsg, autostartMsg,
	)
	fmt.Println(summary)
	winenv.NotifyPopup("Remote Agent 部署成功", summary, false)
}
