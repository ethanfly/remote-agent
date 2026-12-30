package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

type publishHTTPError struct {
	status int
	msg    string
}

func (e *publishHTTPError) Error() string { return e.msg }

type buildPlatform struct {
	OS   string
	Arch string
}

func (s *Server) buildPlatforms() ([]buildPlatform, error) {
	raw := s.cfg.AgentBuildPlatforms
	if len(raw) == 0 {
		raw = []string{"windows/amd64", "linux/amd64"}
	}
	seen := map[string]bool{}
	var out []buildPlatform
	for _, item := range raw {
		parts := strings.Split(strings.TrimSpace(item), "/")
		if len(parts) != 2 {
			return nil, fmt.Errorf("AGENT_BUILD_PLATFORMS 配置无效：%s", item)
		}
		osName := strings.ToLower(strings.TrimSpace(parts[0]))
		arch := strings.ToLower(strings.TrimSpace(parts[1]))
		if !validAgentOS[osName] || !validAgentArch[arch] {
			return nil, fmt.Errorf("不支持的构建平台：%s", item)
		}
		key := osName + "/" + arch
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, buildPlatform{OS: osName, Arch: arch})
	}
	if len(out) == 0 {
		return nil, errors.New("没有可构建的平台")
	}
	return out, nil
}

func (s *Server) buildDir() string {
	dir := strings.TrimSpace(s.cfg.AgentBuildDir)
	if dir == "" {
		return "./data/buildsrc"
	}
	return dir
}

func (s *Server) goBin() string {
	if bin := strings.TrimSpace(s.cfg.GoBin); bin != "" {
		return bin
	}
	return "go"
}

// The linker overwrites main.Version, so verify the source before stamping it.
func checkAgentSource(dir, version string) error {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "cmd", "agentd", "main.go"), nil, 0)
	if err == nil {
		if obj := file.Scope.Lookup("Version"); obj != nil && obj.Kind == ast.Var {
			if decl, ok := obj.Decl.(*ast.ValueSpec); ok && len(decl.Values) == 1 {
				if lit, ok := decl.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					v, err := strconv.Unquote(lit.Value)
					if err == nil && v != "" && v == strings.TrimPrefix(version, "v") {
						return nil
					}
				}
			}
		}
	}
	return fmt.Errorf("构建源码版本与服务端 v%s 不匹配，请先同步 AGENT_BUILD_DIR", version)
}

func (s *Server) autoBuildPreflight() error {
	if _, ok := s.loadSigningKey(); !ok {
		return errors.New("尚未配置签名密钥：请先生成签名密钥，或设置 AGENT_UPDATE_PRIVKEY")
	}
	dir := s.buildDir()
	if fi, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil || fi.IsDir() {
		return fmt.Errorf("服务端未部署构建源码：%s 缺少 go.mod（请设置 AGENT_BUILD_DIR 并上传源码）", dir)
	}
	if fi, err := os.Stat(filepath.Join(dir, "cmd", "agentd")); err != nil || !fi.IsDir() {
		return fmt.Errorf("服务端构建源码缺少 cmd/agentd：%s", dir)
	}
	bin := s.goBin()
	if abs, err := exec.LookPath(bin); err != nil || abs == "" {
		return fmt.Errorf("未找到 Go 编译器：%s（请安装 Go 或设置 GO_BIN）", bin)
	}
	return checkAgentSource(dir, s.version)
}

func parseNumericVersion(v string) ([3]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func compareVersions(a, b string) int {
	av, aok := parseNumericVersion(a)
	bv, bok := parseNumericVersion(b)
	if !aok || !bok {
		return strings.Compare(strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v"))
	}
	for i := 0; i < 3; i++ {
		if av[i] < bv[i] {
			return -1
		}
		if av[i] > bv[i] {
			return 1
		}
	}
	return 0
}

func bumpPatchVersion(v string) string {
	n, ok := parseNumericVersion(v)
	if !ok {
		return "1.0.0"
	}
	return fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]+1)
}

// suggestClientVersion returns the next client release version: the server
// version while the published client is older than the server, otherwise the
// next patch above the published client.
func suggestClientVersion(serverVersion, latestClient string) string {
	server := strings.TrimPrefix(strings.TrimSpace(serverVersion), "v")
	latest := strings.TrimPrefix(strings.TrimSpace(latestClient), "v")
	if server == "" || !validReleaseVersion(server) {
		server = "1.0.0"
	}
	if latest == "" {
		return server
	}
	if compareVersions(latest, server) >= 0 {
		if _, ok := parseNumericVersion(latest); ok {
			return bumpPatchVersion(latest)
		}
		return bumpPatchVersion(server)
	}
	return server
}

func (s *Server) latestPublishedClientVersion() string {
	platforms, err := s.buildPlatforms()
	if err != nil {
		platforms = []buildPlatform{{"windows", "amd64"}, {"linux", "amd64"}}
	}
	latest := ""
	for _, p := range platforms {
		if m, err := s.readManifestVersion(p.OS, p.Arch, ""); err == nil && m != nil {
			if latest == "" || compareVersions(m.Version, latest) > 0 {
				latest = m.Version
			}
		}
	}
	return latest
}

func (s *Server) publishAgentBytes(user *store.User, version, osName, arch, notes string, data []byte) (*proto.UpdateManifest, error) {
	priv, ok := s.loadSigningKey()
	if !ok {
		return nil, &publishHTTPError{http.StatusConflict, "尚未配置签名密钥：请先点击「生成签名密钥」，或设置 AGENT_UPDATE_PRIVKEY"}
	}
	if envPub := strings.TrimSpace(s.cfg.AgentUpdatePubKey); envPub != "" {
		derived := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
		if !strings.EqualFold(envPub, derived) {
			return nil, &publishHTTPError{http.StatusInternalServerError, "AGENT_UPDATE_PUBKEY 与签名私钥不匹配，发布已中止"}
		}
	}
	version = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(version)), "v")
	osName = strings.ToLower(strings.TrimSpace(osName))
	arch = strings.ToLower(strings.TrimSpace(arch))
	if !validReleaseVersion(version) {
		return nil, &publishHTTPError{http.StatusBadRequest, "版本号格式无效：" + version}
	}
	if !validAgentOS[osName] || !validAgentArch[arch] {
		return nil, &publishHTTPError{http.StatusBadRequest, "不支持的平台：" + osName + "/" + arch}
	}
	if len(data) > maxAgentUploadBytes {
		return nil, &publishHTTPError{http.StatusRequestEntityTooLarge, "文件过大（上限 96MB）"}
	}
	if !validAgentBinary(osName, data) {
		return nil, &publishHTTPError{http.StatusBadRequest, fmt.Sprintf("构建产物不是有效的 %s 可执行程序", osName)}
	}
	if !bytes.Contains(data, []byte(version)) {
		return nil, &publishHTTPError{http.StatusBadRequest, "二进制中找不到版本字符串 " + version + "；请确认构建参数一致"}
	}
	sum := sha256.Sum256(data)
	sig := ed25519.Sign(priv, sum[:])
	name := proto.AgentBinaryName(osName, arch)
	if err := os.MkdirAll(s.cfg.AgentUpdateDir, 0o755); err != nil {
		return nil, &publishHTTPError{http.StatusInternalServerError, "创建更新目录失败：" + err.Error()}
	}
	if err := writeFileAtomic(filepath.Join(s.cfg.AgentUpdateDir, name), data, 0o755); err != nil {
		return nil, &publishHTTPError{http.StatusInternalServerError, "保存二进制失败：" + err.Error()}
	}
	manifest := proto.UpdateManifest{
		Version:          version,
		OS:               osName,
		Arch:             arch,
		Filename:         name,
		SHA256:           hex.EncodeToString(sum[:]),
		SignatureEd25519: hex.EncodeToString(sig),
		DownloadURL:      "/api/v1/agent/download/" + name,
		Notes:            strings.TrimSpace(notes),
		PublishedAt:      time.Now().UTC().Format(time.RFC3339),
		Size:             int64(len(data)),
		PublishedBy:      user.Username + " (auto-build)",
	}
	mb, _ := json.MarshalIndent(manifest, "", "  ")
	if err := writeFileAtomic(s.manifestPath(osName, arch), mb, 0o644); err != nil {
		return nil, &publishHTTPError{http.StatusInternalServerError, "写入 manifest 失败：" + err.Error()}
	}
	s.archiveRelease(manifest, data)
	s.logger.Info("published auto-built agent release", "version", version, "os", osName, "arch", arch, "sha256", manifest.SHA256, "bytes", len(data), "by", user.Username)
	s.broker.BroadcastUsers("agent_release_published", manifest)
	return &manifest, nil
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if !strings.HasPrefix(item, prefix) {
			out = append(out, item)
		}
	}
	return append(out, prefix+value)
}

func (s *Server) buildAgentBinary(ctx context.Context, platform buildPlatform, version, outPath string) error {
	dir := s.buildDir()
	cacheDir := filepath.Join(dir, ".gocache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return fmt.Errorf("创建 Go 缓存目录失败：%w", err)
	}
	ldflags := fmt.Sprintf("-s -w -X main.Version=%s", version)
	if platform.OS == "windows" {
		ldflags = fmt.Sprintf("-s -w -H=windowsgui -X main.Version=%s", version)
	}
	cmd := exec.CommandContext(ctx, s.goBin(), "build", "-trimpath", "-ldflags", ldflags, "-o", outPath, "./cmd/agentd")
	cmd.Dir = dir
	env := os.Environ()
	env = setEnv(env, "CGO_ENABLED", "0")
	env = setEnv(env, "GOOS", platform.OS)
	env = setEnv(env, "GOARCH", platform.Arch)
	env = setEnv(env, "GOCACHE", cacheDir)
	env = setEnv(env, "GOTOOLCHAIN", "local")
	if _, err := os.Stat(filepath.Join(dir, "vendor", "modules.txt")); err == nil {
		env = setEnv(env, "GOFLAGS", "-mod=vendor")
		env = setEnv(env, "GOPROXY", "off")
	} else if strings.TrimSpace(os.Getenv("GOPROXY")) == "" {
		env = setEnv(env, "GOPROXY", "https://goproxy.cn,direct")
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s/%s 构建失败：%s", platform.OS, platform.Arch, msg)
	}
	return nil
}

// handleAutoBuildAgent builds fresh agent binaries from the server-side source
// snapshot, signs/publishes them as the given (or auto-bumped) version, and
// optionally pushes the update to every device the caller can manage.
func (s *Server) handleAutoBuildAgent(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		Version   string   `json:"version"`
		Notes     string   `json:"notes"`
		Push      *bool    `json:"push"`
		DeviceIDs []string `json:"device_ids"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONAllowEmpty(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}
	if err := s.autoBuildPreflight(); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	platforms, err := s.buildPlatforms()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	latestClient := s.latestPublishedClientVersion()
	version := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Version)), "v")
	if version == "" {
		version = suggestClientVersion(s.version, latestClient)
	}
	if !validReleaseVersion(version) {
		writeError(w, http.StatusBadRequest, "版本号格式无效："+req.Version)
		return
	}
	if latestClient != "" && compareVersions(version, latestClient) <= 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("版本号必须高于当前最新发布版本 v%s", latestClient))
		return
	}

	tmpDir, err := os.MkdirTemp(s.cfg.AgentUpdateDir, ".build-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建构建临时目录失败："+err.Error())
		return
	}
	defer os.RemoveAll(tmpDir)

	notes := strings.TrimSpace(req.Notes)
	if notes == "" {
		notes = "界面自动构建发布 v" + version
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	type built struct {
		platform buildPlatform
		data     []byte
	}
	var artifacts []built
	for _, p := range platforms {
		outPath := filepath.Join(tmpDir, proto.AgentBinaryName(p.OS, p.Arch))
		if err := s.buildAgentBinary(ctx, p, version, outPath); err != nil {
			writeError(w, http.StatusInternalServerError, "自动构建失败："+err.Error())
			return
		}
		data, err := os.ReadFile(outPath)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "读取构建产物失败："+err.Error())
			return
		}
		artifacts = append(artifacts, built{platform: p, data: data})
	}

	var manifests []proto.UpdateManifest
	for _, a := range artifacts {
		m, err := s.publishAgentBytes(user, version, a.platform.OS, a.platform.Arch, notes, a.data)
		if err != nil {
			status := http.StatusInternalServerError
			var pe *publishHTTPError
			if errors.As(err, &pe) {
				status = pe.status
			}
			writeError(w, status, err.Error())
			return
		}
		manifests = append(manifests, *m)
	}

	doPush := req.Push == nil || *req.Push
	filterIDs := map[string]bool{}
	for _, id := range req.DeviceIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			filterIDs[trimmed] = true
		}
	}
	reached := []string{}
	queued := []string{}
	alreadyCurrent := []string{}
	var pushErr string
	if doPush {
		byPlatform := map[string]*proto.UpdateManifest{}
		for i := range manifests {
			m := &manifests[i]
			byPlatform[m.OS+"/"+m.Arch] = m
		}
		devices, derr := s.store.ListDevicesForUser(r.Context(), user)
		if derr != nil {
			pushErr = derr.Error()
		} else {
			for i := range devices {
				d := devices[i]
				if len(filterIDs) > 0 && !filterIDs[d.ID] {
					continue
				}
				role, ok := s.store.GetUserDeviceRole(r.Context(), user, &d)
				if !ok || !role.CanManage() {
					continue
				}
				osName := d.OS
				arch := d.Arch
				if osName == "" {
					osName = "windows"
				}
				if arch == "" {
					arch = "amd64"
				}
				m := byPlatform[osName+"/"+arch]
				if m == nil {
					continue
				}
				status, perr := s.pushOrQueueUpdate(r, user, &d, m)
				if perr != nil {
					continue
				}
				switch status {
				case "pushed":
					reached = append(reached, d.Name)
				case "queued":
					queued = append(queued, d.Name)
				case "already_current":
					alreadyCurrent = append(alreadyCurrent, d.Name)
				}
			}
		}
	}

	s.logger.Info("auto-built agent release", "version", version, "platforms", len(manifests), "push", doPush, "canary_count", len(filterIDs), "by", user.Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"version":         version,
		"releases":        manifests,
		"pushed":          doPush,
		"canary":          len(filterIDs) > 0,
		"reached":         reached,
		"queued":          queued,
		"already_current": alreadyCurrent,
		"push_error":      pushErr,
	})
}
