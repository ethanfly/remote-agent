package localagents

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Card struct {
	program string
	ID      Provider `json:"id"`
	Desktop bool     `json:"desktop"`
	CLI     bool     `json:"cli"`
	Version string   `json:"version"`
	Read    bool     `json:"read"`
	Write   bool     `json:"write"`
}

var versionPattern = regexp.MustCompile(`(?i)^(?:[a-z][a-z0-9 ._-]{0,40} )?v?([0-9]{1,6}[.][0-9]{1,6}[.][0-9]{1,6})(?:[-+ ].{0,60})?$`)

// Only the numeric release leaves the device. Never inherit project cwd or API keys.
type outputLimit []byte

func (buf *outputLimit) Write(data []byte) (int, error) {
	*buf = append(*buf, data[:min(len(data), 32768-len(*buf))]...)
	return len(data), nil
}
func version(ctx context.Context, path string) string {
	output := inspectCLI(ctx, path, "--version")
	if len(output) >= 512 {
		return ""
	}
	match := versionPattern.FindStringSubmatch(strings.TrimSpace(output))
	if match == nil {
		return ""
	}
	return match[1]
}
type cliCacheKey struct {
	path string
	arg  string
	size int64
	mod  int64
}

var cliInspectCache sync.Map // cliCacheKey -> string

func inspectCLI(ctx context.Context, path string, args ...string) string {
	var cacheKey cliCacheKey
	canCache := len(args) == 1
	if canCache {
		if fi, err := os.Stat(path); err == nil {
			cacheKey = cliCacheKey{path: path, arg: args[0], size: fi.Size(), mod: fi.ModTime().UnixNano()}
			if cached, ok := cliInspectCache.Load(cacheKey); ok {
				return cached.(string)
			}
		} else {
			canCache = false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "agent-version-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	program := path
	if filepath.Ext(path) == ".js" || filepath.Base(path) == "opencode" && filepath.Base(filepath.Dir(filepath.Dir(path))) == "opencode-ai" {
		program = "/usr/bin/node"
		if runtime.GOOS == "windows" {
			program = filepath.Join(os.Getenv("ProgramFiles"), "nodejs", "node.exe")
		}
		if !trustedFile(program, true) {
			return ""
		}
		args = append([]string{path}, args...)
	}
	cmd := exec.CommandContext(ctx, program, args...)
	hideWindow(cmd)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "APPDATA=" + dir, "LOCALAPPDATA=" + dir, "PATH=/usr/bin:/bin", "NO_COLOR=1"}
	if runtime.GOOS == "windows" {
		cmd.Env[4] = "PATH=" + filepath.Join(os.Getenv("SystemRoot"), "System32")
	}
	cmd.WaitDelay = 300 * time.Millisecond
	var buf outputLimit
	cmd.Stdout = &buf
	if cmd.Run() != nil || len(buf) >= 32768 {
		return ""
	}
	out := string(buf)
	if canCache {
		cliInspectCache.Store(cacheKey, out)
	}
	return out
}
func supportsACP(ctx context.Context, path string) bool {
	match := regexp.MustCompile(`(?m)^\s*(?:[a-zA-Z_-]+\s+)?acp(?:\s|$)`).FindStringSubmatch(inspectCLI(ctx, path, "--help"))
	return match != nil
}

func trustedFile(path string, executable bool) bool {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\`) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" && (info.Mode()&0022 != 0 || executable && info.Mode()&0111 == 0) {
		return false
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		stat, err := os.Lstat(dir)
		if err != nil || !stat.IsDir() || stat.Mode()&os.ModeSymlink != 0 || runtime.GOOS != "windows" && stat.Mode()&0022 != 0 && stat.Mode()&os.ModeSticky == 0 {
			return false
		}
		if filepath.Dir(dir) == dir {
			return true
		}
	}
}

func ValidInventory(cards []Card) bool {
	catalog := Catalog()
	if len(cards) != len(catalog) {
		return false
	}
	for i, c := range cards {
		if c.ID != catalog[i].ID {
			return false
		}
		if c.Version != "" {
			m := versionPattern.FindStringSubmatch(c.Version)
			if !c.CLI || m == nil || m[1] != c.Version {
				return false
			}
		}
	}
	return true
}

func Probe(ctx context.Context) ([]Card, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	catalog := Catalog()
	system := trustedPath(home, os.Getenv("PATH"))
	cards := make([]Card, len(catalog))
	var wg sync.WaitGroup
	for i, d := range catalog {
		wg.Add(1)
		go func(idx int, id Provider) {
			defer wg.Done()
			found, e := scanProvider(ctx, runtime.GOOS, home, system, version, id)
			if e != nil || len(found) != 1 {
				return
			}
			c := found[0]
			c.Write = c.Version != "" && (!usesACP(c.ID) || supportsACP(ctx, c.program))
			cards[idx] = c
		}(i, d.ID)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return cards, nil
}

// Ignore relative entries, project bins and arbitrary PATH overrides.
func trustedPath(home, search string) []string {
	allowed := []string{filepath.Join(home, "bin"), filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".volta", "bin")}
	var dirs []string
	if runtime.GOOS == "linux" {
		dirs = []string{"/usr/local/bin", "/usr/bin"}
		allowed = append(allowed, "/opt/bin")
	}
	for _, entry := range filepath.SplitList(search) {
		if !filepath.IsAbs(entry) {
			continue
		}
		for _, candidate := range allowed {
			if filepath.Clean(entry) == candidate {
				dirs = append(dirs, candidate)
				break
			}
		}
	}
	return dirs
}

// Resolve known package entries directly, without executing npm shell shims.
func npmEntries(id Provider, platform, home string, dirs []string) []string {
	entry := map[Provider]string{Pi: "@mariozechner/pi-coding-agent/dist/cli.js", Codex: "@openai/codex/bin/codex.js", Claude: "@anthropic-ai/claude-code/cli.js", OpenCode: "opencode-ai/bin/opencode"}[id]
	if entry == "" {
		return nil
	}
	if platform == "windows" {
		return []string{filepath.Join(home, "AppData/Roaming/npm/node_modules", entry)}
	}
	var paths []string
	for _, dir := range dirs {
		if dir == "/usr/bin" || dir == "/usr/local/bin" || dir == filepath.Join(home, ".npm-global/bin") {
			paths = append(paths, filepath.Join(filepath.Dir(dir), "lib/node_modules", entry))
		}
	}
	return paths
}

// Official standalone installs point bin and current through Windows junctions.
// Pin the resolved executable to a direct child of the user's releases tree;
// keep the normal symlink checks on the actual path passed to the process.
func standaloneCodex(home string) string {
	base := filepath.Join(home, ".codex", "packages", "standalone")
	target, err := os.Readlink(filepath.Join(base, "current"))
	if err != nil || !filepath.IsAbs(target) || filepath.Clean(target) != target || !strings.EqualFold(filepath.Dir(target), filepath.Join(base, "releases")) {
		return ""
	}
	path := filepath.Join(target, "bin", "codex.exe")
	if !trustedFile(path, true) {
		return ""
	}
	return path
}

func scan(ctx context.Context, platform, home string, system []string, check func(context.Context, string) string) ([]Card, error) {
	return scanProvider(ctx, platform, home, system, check, "")
}

func scanProvider(ctx context.Context, platform, home string, system []string, check func(context.Context, string) string, only Provider) ([]Card, error) {
	var cards []Card
	for _, d := range Catalog() {
		if only != "" && d.ID != only {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := d.CLI
		if d.ID == Valimart {
			name = "valimart"
		}
		dirs := []string{filepath.Join(home, ".local", "bin")}
		if d.ID == OpenCode {
			dirs = append(dirs, filepath.Join(home, ".opencode", "bin"))
		}
		var paths, desktop []string
		if platform == "windows" {
			local := filepath.Join(home, "AppData", "Local")
			programs := filepath.Join(local, "Programs")
			if d.WindowsCLI != "" {
				paths = append(paths, filepath.Join(local, d.WindowsCLI))
			}
			if d.ID == Codex {
				if path := standaloneCodex(home); path != "" {
					paths = append(paths, path)
				}
			}
			app := map[Provider]string{Codex: "Codex", Claude: "Claude", OpenCode: "OpenCode", Antigravity: "Antigravity", Valimart: d.Label}[d.ID]
			if app != "" {
				desktop = append(desktop, filepath.Join(programs, app, app+".exe"))
				dirs = append(dirs, filepath.Join(programs, app, "bin"))
			}
			if d.ID == Valimart {
				// Valimart Harness 5 ships valimart.exe as a Windows GUI client, not a CLI.
				desktop = append(desktop,
					filepath.Join(programs, app+" 5", app+".exe"),
					filepath.Join(programs, app+" 5", "valimart.exe"),
				)
			}
			dirs = append(dirs, filepath.Join(home, "AppData", "Roaming", "npm"))
			name += ".exe"
		} else {
			app := map[Provider]string{Codex: "codex", Claude: "claude", OpenCode: "opencode", Antigravity: "antigravity", Valimart: "valimart-harness"}[d.ID]
			if app != "" {
				for _, dir := range []string{filepath.Join(home, ".local/share/applications"), "/usr/share/applications"} {
					desktop = append(desktop, filepath.Join(dir, app+".desktop"))
				}
			}
		}
		dirs = append(dirs, system...)
		for _, dir := range dirs {
			paths = append(paths, filepath.Join(dir, name))
		}
		paths = append(paths, npmEntries(d.ID, platform, home, system)...)
		if managed, _ := managedCLI(ctx, home, d.ID); managed != "" {
			paths = append([]string{managed}, paths...)
		}
		card := Card{ID: d.ID}
		for _, source := range storage(d) {
			p := filepath.Join(home, source)
			if plainDir(p) || trustedFile(p, false) {
				card.Read = true
				break
			}
		}
		for _, path := range desktop {
			if trustedFile(path, false) {
				card.Desktop = true
				break
			}
		}
		seen := map[string]bool{}
		for _, path := range paths {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if seen[path] {
				continue
			}
			seen[path] = true
			if !trustedFile(path, filepath.Ext(path) != ".js") {
				continue
			}
			card.CLI = true
			card.program = path
			card.Version = check(ctx, path)
			if card.Version != "" {
				break
			}
		}
		cards = append(cards, card)
	}
	return cards, ctx.Err()
}
