package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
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
	"github.com/ethanfly/remote-agent/internal/agent/logging"
	"github.com/ethanfly/remote-agent/internal/agent/tray"
	"github.com/ethanfly/remote-agent/internal/agent/updater"
	"github.com/ethanfly/remote-agent/internal/agent/winenv"
	"github.com/ethanfly/remote-agent/internal/agent/wsclient"
	"github.com/ethanfly/remote-agent/proto"
)

var Version = "1.19.0"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func confirmPackage(ctx context.Context, reason string, args []byte) bool {
	promptCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return exec.CommandContext(promptCtx, "/usr/bin/zenity", "--question", "--no-markup", "--default-cancel", "--text="+reason+"\n"+string(args)).Run() == nil
}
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
	case "watchdog":
		watchdogCmd(args)
	case "recover":
		recoverCmd(args)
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

	var logOut io.Writer = os.Stdout
	if lf, lerr := logging.OpenDefault(); lerr == nil {
		defer lf.Close()
		logOut = io.MultiWriter(lf, logging.SafeConsoleWriter())
	} else {
		fmt.Fprintf(os.Stderr, "local log file unavailable: %v\n", lerr)
	}
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	g := guard.New(cfg.AllowedRoots, proto.DefaultDevicePolicy())
	ex := executor.New(g)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	updater.ScheduleOldCleanup()

	resolvedCfgPath := *cfgPath
	if resolvedCfgPath == "" {
		resolvedCfgPath, _ = config.DefaultPath()
	}
	ex.ProjectHistory(resolvedCfgPath+".history", token)
	pendingStatePath := updater.DefaultPendingPath(resolvedCfgPath)

	// Startup recovery: if a pending-update record exists and the running binary
	// is NOT the expected new version, an earlier launch failed before or after
	// swap — restore the previous binary cleanly and exit.
	pendingAtStart, _ := updater.ReadPending(pendingStatePath)
	logger.Info("agentd run starting", "version", Version, "pid", os.Getpid(), "config", resolvedCfgPath, "pending_update", pendingAtStart != nil)
	if pendingAtStart != nil && Version != pendingAtStart.ToVersion {
		logger.Warn("pending update mismatch at startup; running rollback to previous binary",
			"running", Version, "expected", pendingAtStart.ToVersion)
		if err := updater.RollbackPending(pendingStatePath, "startup version mismatch: running binary is not the expected updated version"); err == nil {
			os.Exit(0)
		}
	}

	var tr *tray.Tray
	var ws *wsclient.Client
	var confirmedRegistration atomic.Bool

	// Self-update orchestration: pushes from the server, a startup check, and a
	// slow periodic poll all funnel through checkAndUpdate, which never overlaps.
	var updating atomic.Bool
	checkAndUpdate := func(reason string, targetVersion string) {
		if !updating.CompareAndSwap(false, true) {
			logger.Info("update already in progress; ignoring", "reason", reason)
			return
		}
		defer updating.Store(false)
		explicit := strings.TrimSpace(targetVersion) != "" || strings.HasPrefix(reason, "pushed")
		report := func(phase string, version, from, msg string, pct int) {
			if ws != nil {
				ws.ReportUpdateProgress(proto.UpdateProgressPayload{
					Phase: phase, Version: version, From: from, Message: msg, Progress: pct,
				})
			}
		}
		m, err := updater.FetchManifest(context.Background(), cfg.ServerURL, Version, targetVersion)
		if err != nil {
			logger.Warn("agent update check failed", "reason", reason, "err", err)
			if explicit {
				report(proto.UpdatePhaseFailed, targetVersion, Version, "获取更新清单失败："+err.Error(), 0)
			}
			return
		}
		if m == nil {
			logger.Info("agent is up to date", "version", Version, "reason", reason)
			if explicit {
				report(proto.UpdatePhaseDone, Version, Version, "当前已是目标版本 v"+Version, 100)
			}
			return
		}
		if cfg.LastUpdateSHA == m.SHA256 {
			logger.Warn("published release already applied but binary version still differs; skipping to avoid update loop",
				"running", Version, "published", m.Version)
			if explicit {
				report(proto.UpdatePhaseFailed, m.Version, Version, "该版本发布包此前已尝试更新但未生效，为避免无限循环已自动跳过；请发布新的构建版本后重试", 0)
			}
			return
		}
		if cfg.UpdatePubKey == "" {
			logger.Warn("ignoring agent update: no update_pubkey pinned for this device", "published", m.Version)
			report(proto.UpdatePhaseFailed, m.Version, Version, "设备未固定更新公钥 update_pubkey，拒绝更新", 0)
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
		err = updater.ApplyWithOptions(context.Background(), cfg.ServerURL, m, cfg.UpdatePubKey, restartArgs, updater.ApplyOptions{
			FromVersion: Version,
			PendingFile: pendingStatePath,
			OnProgress: func(phase, msg string, pct int) {
				report(phase, m.Version, Version, msg, pct)
			},
		})
		if err != nil {
			logger.Error("agent update failed", "err", err)
			report(proto.UpdatePhaseFailed, m.Version, Version, "更新失败："+err.Error(), 0)
			if tr != nil {
				tr.Notify("Remote Agent 更新失败", err.Error(), true)
			}
			return
		}
		// Record applied digest BEFORE exit: if the new build cannot connect and
		// rolls back, this prevents the 45s startup check from installing the same
		// broken build in an infinite loop.
		cfg.LastUpdateSHA = m.SHA256
		_ = config.Save(*cfgPath, cfg)
		logger.Info("agent updated; new process launched, exiting", "version", m.Version)
		stop()
	}

	// In-process confirmation watchdog (redundant with the external watchdog):
	// when this binary was just launched by ApplyWithOptions, require a successful
	// server registration within 90s or self-rollback. Also clears pending state
	// and reports phase=done once connected.
	if pendingAtStart != nil && pendingAtStart.ToVersion == Version {
		fromVer := pendingAtStart.FromVersion
		go func() {
			select {
			case <-time.After(90 * time.Second):
				if !confirmedRegistration.Load() {
					logger.Error("new daemon failed to register within 90s; rolling back via in-process watchdog")
					stop()
					_ = updater.RollbackPending(pendingStatePath, "failed to connect and register within 90s after update")
					os.Exit(1)
				}
			case <-ctx.Done():
			}
		}()
		_ = fromVer
	}

	go func() {
		select {
		case <-time.After(45 * time.Second):
		case <-ctx.Done():
			return
		}
		checkAndUpdate("startup check", "")
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkAndUpdate("periodic check", "")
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
			if runtime.GOOS == "linux" && a.Tool == proto.AgentInstall && a.RequireLocal {
				go func() {
					approved := confirmPackage(ctx, a.Reason, a.Args)
					_ = ws.SendApprovalDecision(a.ApprovalID, a.CallID, approved, "local package approval")
				}()
				return
			}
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
			// Confirm a pending self-update and report rollback notices to server.
			if pendingAtStart != nil && Version == pendingAtStart.ToVersion {
				confirmedRegistration.Store(true)
				_ = os.Remove(pendingStatePath)
				if ws != nil {
					ws.ReportUpdateProgress(proto.UpdateProgressPayload{
						Phase: proto.UpdatePhaseDone, Version: Version, From: pendingAtStart.FromVersion,
						Message: "已成功更新并连接到服务器", Progress: 100,
					})
				}
				logger.Info("self-update confirmed online", "from", pendingAtStart.FromVersion, "to", Version)
			}
			if notice, _ := updater.ConsumeRollbackNotice(pendingStatePath); notice != nil && ws != nil {
				ws.ReportUpdateProgress(proto.UpdateProgressPayload{
					Phase: proto.UpdatePhaseFailed, Version: notice.ToVersion, From: notice.FromVersion,
					Message: fmt.Sprintf("更新到 v%s 后未能上线，已自动回滚到旧版本：%s", notice.ToVersion, notice.Reason),
				})
			}
		},
		OnUpdateNotify: func(u proto.UpdateNotifyPayload) {
			checkAndUpdate("pushed by "+u.By, u.Version)
		},
		OnInputControlState: func(active bool, by string, expiresAt int64, reason string) {
			if tr != nil {
				tr.SetInputControlActive(active)
				if active {
					tr.Notify("Remote Agent 远程控制已开启",
						fmt.Sprintf("%s 正在远程操作此电脑的鼠标键盘（授权至 %s）。本机托盘右键菜单可随时点「Stop Remote Input Control」或「Pause / Emergency Stop」终止。", by, time.UnixMilli(expiresAt).Format("15:04:05")), true)
				} else {
					tr.Notify("Remote Agent 远程控制已结束", fmt.Sprintf("远程键鼠控制已停止（%s）。", reason), false)
				}
			}
		},
		OnScreenCapture: func(call proto.ToolCallPayload) {
			if tr == nil {
				return
			}
			if call.Tool == proto.ScreenVideoCapability {
				tr.Notify("Remote Agent 实时视频", fmt.Sprintf("%s 正在实时观看屏幕，可从托盘停止远程控制或急停。", call.RequestedBy), true)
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
			if runtime.GOOS == "linux" && (call.Tool == proto.AgentInstall || call.Tool == proto.TerminalCapability) {
				return confirmPackage(ctx, reason, call.Args)
			}
			if tr == nil || *noTray {
				return false
			}
			body := fmt.Sprintf("Direct high-risk call arrived!\nTool: %s\nRisk: %s\nReason: %s\n\nArgs:\n%s\n\nAllow execution?", call.Tool, risk, reason, string(call.Args))
			return tr.PromptSync("Remote Agent - Local Confirmation", body)
		},
	}

	ws = wsclient.New(cfg, token, Version, g, ex, hooks, logger)

	// On non-Windows platforms tray.Run() is a non-blocking stub; running it on
	// the main goroutine would exit the process immediately and kill ws.Run.
	if *noTray || runtime.GOOS != "windows" {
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
		OnStopInput: func() {
			ws.RevokeInputGrant("stopped by local user via tray menu")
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

func watchdogCmd(args []string) {
	fs := flag.NewFlagSet("watchdog", flag.ExitOnError)
	state := fs.String("state", "", "Path to update-pending.json state file")
	_ = fs.Parse(args)
	if strings.TrimSpace(*state) == "" {
		os.Exit(2)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := updater.RunWatchdog(*state, logger); err != nil {
		logger.Error("watchdog exited with error", "err", err)
		os.Exit(1)
	}
}

func recoverCmd(args []string) {
	fs := flag.NewFlagSet("recover", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	state := fs.String("state", "", "Pending state file path (defaults to update-pending.json next to agent.json)")
	_ = fs.Parse(args)
	sp := strings.TrimSpace(*state)
	if sp == "" {
		p := *cfgPath
		if p == "" {
			p, _ = config.DefaultPath()
		}
		sp = updater.DefaultPendingPath(p)
	}
	if err := updater.RollbackPending(sp, "manual recovery via agentd recover"); err != nil {
		fmt.Fprintf(os.Stderr, "Rollback failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Rollback restored previous binary (or nothing was pending).")
}

func installAutostartCmd(args []string) {
	fs := flag.NewFlagSet("install-autostart", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Config file path (optional)")
	_ = fs.Parse(args)
	if err := autostart.Install(*cfgPath); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to install autostart: %v\n", err)
		os.Exit(1)
	}
	if runtime.GOOS == "windows" {
		fmt.Println("Autostart scheduled task 'RemoteAgentDaemon' installed for current user logon.")
		return
	}
	fmt.Println("Autostart systemd service 'remote-agent.service' installed and started.")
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

	// If an older agentd.exe is running/locked, rename it to a unique backup first.
	if _, err := os.Stat(destExe); err == nil {
		_ = os.Rename(destExe, fmt.Sprintf("%s.old.%d", destExe, os.Getpid()))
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
