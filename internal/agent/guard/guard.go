// Package guard implements the Windows-aware local security boundary inside
// agentd. It independently validates paths, sensitive files, and command risk
// levels regardless of what the control-plane server sends.
package guard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/ethanfly/remote-agent/proto"
)

var (
	ErrPathDenied = errors.New("path outside allowed roots or forbidden")
	ErrBadPath    = errors.New("invalid path")
)

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

var sensitiveFilePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[\\/])\.env(\.|$)`),
	regexp.MustCompile(`(?i)(^|[\\/])\.ssh([\\/]|$)`),
	regexp.MustCompile(`(?i)(^|[\\/])\.aws([\\/]|$)`),
	regexp.MustCompile(`(?i)(^|[\\/])\.kube([\\/]|$)`),
	regexp.MustCompile(`(?i)(^|[\\/])\.git[\\/]config$`),
	regexp.MustCompile(`(?i)\.(pem|key|pfx|p12|kdbx)$`),
	regexp.MustCompile(`(?i)(^|[\\/])(id_rsa|id_ed25519|id_ecdsa|credentials\.json|secrets?\.(json|ya?ml|toml))$`),
}

var criticalCmdPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(format|diskpart|bcdedit|cipher\s+/w)\b`),
	regexp.MustCompile(`(?i)\b(shutdown|restart-computer|stop-computer|reboot|poweroff)\b`),
	regexp.MustCompile(`(?i)\b(rm\s+-[a-z]*r[a-z]*f|rm\s+-[a-z]*f[a-z]*r)\b`),
	regexp.MustCompile(`(?i)\b(del|erase)\s+(/[sqf]\s+){2,}`),
	regexp.MustCompile(`(?i)\b(remove-item|ri|rmdir|rd)\b.*(-recurse|-r|/s)`),
	regexp.MustCompile(`(?i)\breg\s+(delete|add)\b`),
	regexp.MustCompile(`(?i)\b(iex|invoke-expression)\b`),
	regexp.MustCompile(`(?i)(curl|wget|iwr|invoke-webrequest).*\|\s*(sh|bash|pwsh|powershell|iex)`),
}

var highRiskCmdPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bgit\s+push\b.*(--force|-f\b)`),
	regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`),
	regexp.MustCompile(`(?i)\bgit\s+clean\s+-[a-z]*f`),
	regexp.MustCompile(`(?i)\b(net\s+user|net\s+localgroup|icacls|takeown|sc\s+(delete|stop|create)|schtasks)\b`),
	regexp.MustCompile(`(?i)\bset-executionpolicy\b`),
	regexp.MustCompile(`(?i)\b(chmod\s+777|chown\s+-r|sudo\s+)\b`),
	regexp.MustCompile(`(?i)\b(drop\s+table|drop\s+database|truncate\s+table)\b`),
	regexp.MustCompile(`(?i)\b(npm|pip|winget|choco|apt|yum)\s+(install|uninstall)\b`),
	regexp.MustCompile(`(?i)\b(kill|taskkill|stop-process)\b`),
	regexp.MustCompile(`(?i)\b(curl|wget|iwr|invoke-webrequest)\b`),
	regexp.MustCompile(`(?i)\bpowershell\b.*-enc(odedcommand)?\b`),
}

const AllFoldersRoot = "*"

// Guard enforces local allowed_roots and independent risk evaluation.
type Guard struct {
	mu       sync.RWMutex
	roots    []string
	allowAll bool
	policy   proto.DevicePolicy
}

func New(roots []string, policy proto.DevicePolicy) *Guard {
	g := &Guard{policy: policy.Normalize()}
	g.SetRoots(roots)
	return g
}

func (g *Guard) SetRoots(roots []string) {
	cleaned := make([]string, 0, len(roots))
	allowAll := false
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if r == AllFoldersRoot {
			allowAll = true
			cleaned = append(cleaned, AllFoldersRoot)
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		cleaned = append(cleaned, filepath.Clean(abs))
	}
	g.mu.Lock()
	g.roots = cleaned
	g.allowAll = allowAll
	g.mu.Unlock()
}

func (g *Guard) AllowAll() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.allowAll
}

func (g *Guard) Roots() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]string, len(g.roots))
	copy(out, g.roots)
	return out
}

func (g *Guard) SetPolicy(p proto.DevicePolicy) {
	g.mu.Lock()
	g.policy = p.Normalize()
	g.mu.Unlock()
}

func (g *Guard) Policy() proto.DevicePolicy {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.policy
}

// DefaultRoot returns the first concrete allowed root, or home/cwd when "*" is enabled.
func (g *Guard) DefaultRoot() string {
	g.mu.RLock()
	roots := g.roots
	allowAll := g.allowAll
	g.mu.RUnlock()
	for _, r := range roots {
		if r != AllFoldersRoot {
			return r
		}
	}
	if allowAll {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
	}
	cwd, _ := os.Getwd()
	return cwd
}

// ExpandEnv expands Windows %VAR% and Unix $VAR environment variables in a path.
func ExpandEnv(raw string) string {
	var b strings.Builder
	rest := raw
	for {
		i := strings.IndexByte(rest, '%')
		if i < 0 {
			b.WriteString(rest)
			break
		}
		j := strings.IndexByte(rest[i+1:], '%')
		if j < 0 {
			b.WriteString(rest)
			break
		}
		j += i + 1
		b.WriteString(rest[:i])
		name := rest[i+1 : j]
		if name == "" || strings.ContainsAny(name, `\/ `) {
			b.WriteByte('%')
			rest = rest[i+1:]
			continue
		}
		if v, ok := os.LookupEnv(name); ok {
			b.WriteString(v)
		} else {
			b.WriteString(rest[i : j+1])
		}
		rest = rest[j+1:]
	}
	return os.ExpandEnv(b.String())
}

// ResolvePath verifies target lies inside one of allowed_roots (or any non-reserved
// drive/folder when "*" is configured) after resolving symlinks/junctions and
// rejecting Windows device names, ADS streams, and unauthorized UNC paths.
func (g *Guard) ResolvePath(raw string) (string, error) {
	raw = ExpandEnv(strings.TrimSpace(raw))
	if raw == "" {
		if def := g.DefaultRoot(); def != "" {
			raw = def
		} else {
			return "", ErrBadPath
		}
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: null byte in path", ErrBadPath)
	}
	if hasReservedOrADS(raw) {
		return "", fmt.Errorf("%w: forbidden device name or alternate data stream", ErrPathDenied)
	}

	g.mu.RLock()
	roots := append([]string(nil), g.roots...)
	allowAll := g.allowAll
	g.mu.RUnlock()
	if len(roots) == 0 && !allowAll {
		return "", fmt.Errorf("%w: no allowed roots configured", ErrPathDenied)
	}

	isUNC := strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//")
	if isUNC && !anyUNCRoot(roots) {
		return "", fmt.Errorf("%w: UNC paths are disabled", ErrPathDenied)
	}

	candidate := raw
	if !filepath.IsAbs(candidate) {
		base := g.DefaultRoot()
		candidate = filepath.Join(base, candidate)
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadPath, err)
	}
	resolved, err := resolveWithMissingTail(abs)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadPath, err)
	}
	resolved = filepath.Clean(resolved)

	if allowAll {
		return resolved, nil
	}
	for _, root := range roots {
		if isWithinRoot(resolved, root) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrPathDenied, raw)
}

func resolveWithMissingTail(abs string) (string, error) {
	cur := filepath.Clean(abs)
	var tail []string
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			res := r
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return res, nil
		} else if !os.IsNotExist(err) {
			// Permission or IO error on existing path; reject safely only if unreadable root.
			if _, statErr := os.Lstat(cur); os.IsNotExist(statErr) {
				// proceed upward
			} else {
				return "", err
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func isWithinRoot(target, root string) bool {
	t := normalizeForCompare(target)
	r := normalizeForCompare(root)
	if t == r {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(r, sep) {
		r += sep
	}
	return strings.HasPrefix(t, r)
}

func normalizeForCompare(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func anyUNCRoot(roots []string) bool {
	for _, r := range roots {
		if strings.HasPrefix(r, `\\`) {
			return true
		}
	}
	return false
}

func hasReservedOrADS(p string) bool {
	normalized := strings.ReplaceAll(p, "/", `\`)
	// Skip drive prefix like "C:\" when scanning for NTFS Alternate Data Streams (':').
	rest := normalized
	if len(rest) >= 2 && isASCIIAlpha(rest[0]) && rest[1] == ':' {
		rest = rest[2:]
	}
	if strings.Contains(rest, ":") {
		return true
	}
	for _, seg := range strings.Split(rest, `\`) {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		base := seg
		if dot := strings.IndexByte(seg, '.'); dot >= 0 {
			base = seg[:dot]
		}
		base = strings.TrimRight(base, " ")
		if windowsReservedNames[strings.ToUpper(base)] {
			return true
		}
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// IsSensitivePath reports whether path looks like credentials, keys, or secrets.
func IsSensitivePath(p string) bool {
	p = ExpandEnv(p)
	for _, re := range sensitiveFilePatterns {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

// ClassifyRisk independently assesses the risk level of any tool invocation.
// Both server policy and local daemon guard share this logic.
func ClassifyRisk(tool string, args json.RawMessage) (proto.RiskLevel, string) {
	switch tool {
	case proto.ToolProjectChange:
		return proto.RiskHigh, "project change or restore"
	case proto.ToolProjectRead, proto.ToolFSRead, proto.ToolFSList, proto.ToolSearchGlob, proto.ToolSearchGrep, proto.ToolFSReadBase64:
		var p struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &p)
		if IsSensitivePath(p.Path) {
			return proto.RiskHigh, "accesses potentially sensitive file/directory"
		}
		return proto.RiskLow, "read-only workspace operation"

	case proto.ToolFSWrite, proto.ToolFSEdit, proto.ToolFSWriteBase64, proto.ToolFSMkdir, proto.ToolFSRename:
		var p struct {
			Path    string `json:"path"`
			NewPath string `json:"new_path"`
		}
		_ = json.Unmarshal(args, &p)
		if IsSensitivePath(p.Path) || (p.NewPath != "" && IsSensitivePath(p.NewPath)) {
			return proto.RiskHigh, "modifies potentially sensitive file/directory"
		}
		return proto.RiskMedium, "modifies file in workspace"

	case proto.ToolFSRemove:
		var p proto.FSRemoveArgs
		_ = json.Unmarshal(args, &p)
		if p.Recursive {
			return proto.RiskCritical, "recursively deletes a directory and its contents"
		}
		return proto.RiskHigh, "permanently deletes a file or empty directory"

	case proto.ToolInputControl:
		return proto.RiskHigh, "controls mouse and keyboard input on the remote desktop"

	case proto.ToolShellExec:
		var p proto.ShellExecArgs
		_ = json.Unmarshal(args, &p)
		cmd := strings.TrimSpace(p.Command)
		for _, re := range criticalCmdPatterns {
			if re.MatchString(cmd) {
				return proto.RiskCritical, "command matches critical destructive pattern"
			}
		}
		for _, re := range highRiskCmdPatterns {
			if re.MatchString(cmd) {
				return proto.RiskHigh, "command matches high-risk pattern"
			}
		}
		return proto.RiskMedium, "executes shell command"

	case proto.AgentInstall:
		return proto.RiskHigh, "安装签名 CLI 并运行版本检查，请核对版本及 SHA256"
	case proto.AgentPreview:
		return proto.RiskMedium, "检查本机签名安装包"
	case proto.AgentChat:
		return proto.RiskHigh, "Native agent may run tools and access local data. Verify project, model and prompt."
	case proto.AgentHistory:
		return proto.RiskMedium, "reads authorized local agent conversation history"
	case proto.AgentProbe:
		return proto.RiskMedium, "checks installed agent versions"
	case proto.ToolScreenCapture:
		return proto.RiskMedium, "captures the device screen contents"

	default:
		return proto.RiskCritical, "unknown tool"
	}
}

// NeedsApproval determines whether a tool call requires human approval based on
// risk level and device policy.
func NeedsApproval(tool string, risk proto.RiskLevel, policy proto.DevicePolicy) (needsApproval bool, requireLocal bool) {
	// Privacy override: explicit per-screen-approval requirement beats full_control.
	if tool == proto.ToolScreenCapture && policy.ScreenCaptureApproval {
		return true, policy.RequireLocalHighRisk
	}
	if policy.FullControl {
		return false, false
	}
	if risk == proto.RiskCritical {
		return true, policy.RequireLocalHighRisk
	}
	if risk == proto.RiskHigh {
		return true, policy.RequireLocalHighRisk
	}
	switch tool {
	case proto.ToolProjectRead, proto.AgentProbe, proto.AgentHistory, proto.AgentPreview:
		return !policy.AutoApproveRead, false
	case proto.ToolFSRead, proto.ToolFSList, proto.ToolSearchGlob, proto.ToolSearchGrep, proto.ToolFSReadBase64:
		return !policy.AutoApproveRead, false
	case proto.ToolFSWrite, proto.ToolFSEdit, proto.ToolFSWriteBase64, proto.ToolFSMkdir, proto.ToolFSRename:
		return !policy.AutoApproveWrite, false
	case proto.ToolShellExec:
		return !policy.AutoApproveShell, false
	case proto.ToolScreenCapture:
		// Privacy-sensitive but read-only: governed by the read-only auto-approve switch
		// unless ScreenCaptureApproval above overrides it.
		return !policy.AutoApproveRead, false
	default:
		return true, policy.RequireLocalHighRisk
	}
}

// CanScreenCapture reports whether the policy hard-allows screen capture at all.
func CanScreenCapture(policy proto.DevicePolicy) bool {
	return !policy.BlockScreenCapture
}

// A control grant never overrides a separate screenshot approval requirement.
func CanStreamScreen(policy proto.DevicePolicy) bool {
	approval, _ := NeedsApproval(proto.ToolScreenCapture, proto.RiskMedium, policy)
	return policy.AllowRemoteInput && CanScreenCapture(policy) && !approval
}
