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
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/autostart"
	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/cred"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/agent/tray"
	"github.com/ethanfly/remote-agent/internal/agent/updater"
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
		runCmd(nil)
		return
	}

	sub := os.Args[1]
	args := os.Args[2:]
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
	if len(roots) == 0 {
		if cwd, err := os.Getwd(); err == nil {
			roots = append(roots, cwd)
		}
	}

	hostname, _ := os.Hostname()
	if *name == "" {
		*name = hostname
	}
	g := guard.New(roots, proto.DefaultDevicePolicy())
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
