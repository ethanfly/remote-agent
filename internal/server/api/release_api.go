package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

const (
	maxAgentUploadBytes = 96 * 1024 * 1024
	signingKeyFileName  = "signing.key"
	pushUpdateTimeout   = 10 * time.Second
)

var (
	validAgentOS   = map[string]bool{"windows": true, "linux": true, "darwin": true}
	validAgentArch = map[string]bool{"amd64": true, "arm64": true, "386": true}
)

func isAgentBinaryName(name string) bool {
	for osName := range validAgentOS {
		for arch := range validAgentArch {
			if name == proto.AgentBinaryName(osName, arch) {
				return true
			}
		}
	}
	return false
}

// AgentRelease is a published manifest plus whether its artifact is present.
type AgentRelease struct {
	proto.UpdateManifest
	Available bool `json:"available"`
	Current   bool `json:"current"`
}

var releaseVersionRe = regexp.MustCompile(`^[0-9A-Za-z.\-]{1,32}$`)

func validReleaseVersion(v string) bool {
	return releaseVersionRe.MatchString(v) && !strings.Contains(v, "..")
}

func (s *Server) releaseHistoryDir(osName, arch, version string) string {
	return filepath.Join(s.cfg.AgentUpdateDir, "history", osName+"-"+arch, version)
}

// readManifestVersion resolves the active manifest (version == "") or a specific
// archived release version.
func (s *Server) readManifestVersion(osName, arch, version string) (*proto.UpdateManifest, error) {
	osName = strings.ToLower(strings.TrimSpace(osName))
	arch = strings.ToLower(strings.TrimSpace(arch))
	version = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(version)), "v")
	if osName == "" {
		osName = "windows"
	}
	if arch == "" {
		arch = "amd64"
	}
	if !validAgentOS[osName] || !validAgentArch[arch] {
		return nil, os.ErrNotExist
	}
	if version != "" {
		if !validReleaseVersion(version) {
			return nil, os.ErrNotExist
		}
		// Prefer current manifest if it already is this exact version (points to main download URL).
		if cur, err := s.readManifest(osName, arch); err == nil && cur.Version == version {
			cp := *cur
			return &cp, nil
		}
		b, err := os.ReadFile(filepath.Join(s.releaseHistoryDir(osName, arch, version), "manifest.json"))
		if err != nil {
			return nil, err
		}
		var m proto.UpdateManifest
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		return &m, nil
	}
	return s.readManifest(osName, arch)
}

func (s *Server) archiveRelease(m proto.UpdateManifest, data []byte) {
	dir := s.releaseHistoryDir(m.OS, m.Arch, m.Version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.logger.Warn("create release history dir failed", "dir", dir, "err", err)
		return
	}
	hm := m
	hm.DownloadURL = "/api/v1/agent/download-history/" + m.OS + "/" + m.Arch + "/" + m.Version
	_ = writeFileAtomic(filepath.Join(dir, m.Filename), data, 0o755)
	mb, _ := json.MarshalIndent(hm, "", "  ")
	if err := writeFileAtomic(filepath.Join(dir, "manifest.json"), mb, 0o644); err != nil {
		s.logger.Warn("write release history manifest failed", "err", err)
	}
	// Keep only the most recent 20 version folders per platform.
	platDir := filepath.Join(s.cfg.AgentUpdateDir, "history", m.OS+"-"+m.Arch)
	entries, err := os.ReadDir(platDir)
	if err != nil {
		return
	}
	type item struct {
		name string
		mod  int64
	}
	var dirs []item
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		dirs = append(dirs, item{e.Name(), fi.ModTime().UnixMilli()})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].mod > dirs[j].mod })
	for _, old := range dirs[minIntGo(20, len(dirs)):] {
		_ = os.RemoveAll(filepath.Join(platDir, old.name))
	}
}

func minIntGo(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *Server) signingKeyPath() string {
	return filepath.Join(s.cfg.AgentUpdateDir, signingKeyFileName)
}

// loadSigningKey returns the Ed25519 key used to sign published agent binaries.
// Precedence: AGENT_UPDATE_PRIVKEY env, then <AGENT_UPDATE_DIR>/signing.key.
func (s *Server) loadSigningKey() (ed25519.PrivateKey, bool) {
	hexKey := strings.TrimSpace(s.cfg.AgentUpdatePrivKey)
	if hexKey == "" {
		if b, err := os.ReadFile(s.signingKeyPath()); err == nil {
			hexKey = strings.TrimSpace(string(b))
		}
	}
	if hexKey == "" {
		return nil, false
	}
	raw, err := hex.DecodeString(hexKey)
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		s.logger.Error("agent update signing key is malformed; publishing disabled", "path", s.signingKeyPath())
		return nil, false
	}
	return ed25519.PrivateKey(raw), true
}

// updatePublicKey resolves the Ed25519 public key daemons receive at pairing
// and registration. AGENT_UPDATE_PUBKEY wins; otherwise it is derived from the
// signing key so the pair can never drift apart by accident.
func (s *Server) updatePublicKey() string {
	if pub := strings.TrimSpace(s.cfg.AgentUpdatePubKey); pub != "" {
		return pub
	}
	if priv, ok := s.loadSigningKey(); ok {
		return hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	}
	return ""
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return false
	}
	return true
}

func (s *Server) manifestPath(osName, arch string) string {
	return filepath.Join(s.cfg.AgentUpdateDir, proto.AgentManifestName(osName, arch))
}

func (s *Server) readManifest(osName, arch string) (*proto.UpdateManifest, error) {
	b, err := os.ReadFile(s.manifestPath(osName, arch))
	if err != nil {
		// Legacy single-manifest layout from the sign-update CLI.
		b, err = os.ReadFile(filepath.Join(s.cfg.AgentUpdateDir, "manifest.json"))
		if err != nil {
			return nil, err
		}
	}
	var m proto.UpdateManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Server) listReleases() []AgentRelease {
	out := []AgentRelease{}
	seenCurrent := map[string]string{} // "os/arch" -> current version
	entries, err := os.ReadDir(s.cfg.AgentUpdateDir)
	if err == nil {
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasPrefix(name, "manifest-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(s.cfg.AgentUpdateDir, name))
			if err != nil {
				continue
			}
			var m proto.UpdateManifest
			if err := json.Unmarshal(b, &m); err != nil || m.Version == "" {
				continue
			}
			_, statErr := os.Stat(filepath.Join(s.cfg.AgentUpdateDir, filepath.Base(m.Filename)))
			out = append(out, AgentRelease{UpdateManifest: m, Available: statErr == nil, Current: true})
			seenCurrent[m.OS+"/"+m.Arch] = m.Version
		}
	}

	// Include archived historical releases for rollback.
	histRoot := filepath.Join(s.cfg.AgentUpdateDir, "history")
	if plats, err := os.ReadDir(histRoot); err == nil {
		for _, pe := range plats {
			if !pe.IsDir() {
				continue
			}
			vers, err := os.ReadDir(filepath.Join(histRoot, pe.Name()))
			if err != nil {
				continue
			}
			for _, ve := range vers {
				if !ve.IsDir() {
					continue
				}
				mb, err := os.ReadFile(filepath.Join(histRoot, pe.Name(), ve.Name(), "manifest.json"))
				if err != nil {
					continue
				}
				var m proto.UpdateManifest
				if err := json.Unmarshal(mb, &m); err != nil || m.Version == "" {
					continue
				}
				if cv, ok := seenCurrent[m.OS+"/"+m.Arch]; ok && cv == m.Version {
					continue // already represented by the current release entry
				}
				binPath := filepath.Join(histRoot, pe.Name(), ve.Name(), filepath.Base(m.Filename))
				_, statErr := os.Stat(binPath)
				m.DownloadURL = "/api/v1/agent/download-history/" + m.OS + "/" + m.Arch + "/" + m.Version
				out = append(out, AgentRelease{UpdateManifest: m, Available: statErr == nil, Current: false})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].OS != out[j].OS {
			return out[i].OS < out[j].OS
		}
		if out[i].Arch != out[j].Arch {
			return out[i].Arch < out[j].Arch
		}
		if out[i].Current != out[j].Current {
			return out[i].Current
		}
		return out[i].PublishedAt > out[j].PublishedAt
	})
	return out
}

// handleListReleases reports published agent builds and signing status. Any
// authenticated user may read it so device owners can see which build is
// available for their devices; publishing stays admin-only.
func (s *Server) handleListReleases(w http.ResponseWriter, r *http.Request) {
	_, keyConfigured := s.loadSigningKey()
	releases := s.listReleases()
	buildErr := s.autoBuildPreflight()
	autoBuildError := ""
	if buildErr != nil {
		autoBuildError = buildErr.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server_version":         s.version,
		"signing_key_configured": keyConfigured,
		"public_key":             s.updatePublicKey(),
		"releases":               releases,
		"auto_build_ready":       buildErr == nil,
		"auto_build_error":       autoBuildError,
	})
}

// handleCreateSigningKey generates the server-side Ed25519 keypair used to
// sign agent releases. It refuses to rotate an existing key: devices pin the
// public key at pairing time, so silent rotation would break every self-update.
func (s *Server) handleCreateSigningKey(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if _, ok := s.loadSigningKey(); ok {
		writeError(w, http.StatusConflict, "签名密钥已配置；轮换密钥会导致已配对设备拒绝更新，请手动替换 "+s.signingKeyPath())
		return
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := writeFileAtomic(s.signingKeyPath(), []byte(hex.EncodeToString(priv)+"\n"), 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, "写入签名密钥失败："+err.Error())
		return
	}
	pubHex := hex.EncodeToString(pub)
	s.hub.SetUpdatePubKey(s.updatePublicKey())
	s.logger.Info("generated agent update signing key", "public_key", pubHex, "by", currentUser(r).Username)
	writeJSON(w, http.StatusCreated, map[string]any{"public_key": pubHex, "configured": true})
}

func validAgentBinary(osName string, data []byte) bool {
	if len(data) < 64 {
		return false
	}
	switch osName {
	case "windows":
		return data[0] == 'M' && data[1] == 'Z'
	case "linux":
		return data[0] == 0x7f && data[1] == 'E' && data[2] == 'L' && data[3] == 'F'
	case "darwin":
		switch data[0] {
		case 0xcf, 0xfe, 0xca:
			return true
		}
	}
	return false
}

// handlePublishAgent accepts a built agentd binary (multipart: file, version,
// notes, os, arch), verifies it, signs it, and atomically publishes the manifest
// that /api/v1/agent/latest serves and the one-click installer installs from.
func (s *Server) handlePublishAgent(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if !s.requireAdmin(w, r) {
		return
	}
	priv, ok := s.loadSigningKey()
	if !ok {
		writeError(w, http.StatusConflict, "尚未配置签名密钥：请先点击「生成签名密钥」，或设置 AGENT_UPDATE_PRIVKEY")
		return
	}
	if envPub := strings.TrimSpace(s.cfg.AgentUpdatePubKey); envPub != "" {
		derived := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
		if !strings.EqualFold(envPub, derived) {
			writeError(w, http.StatusInternalServerError, "AGENT_UPDATE_PUBKEY 与签名私钥不匹配，发布已中止")
			return
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxAgentUploadBytes+(2*1024*1024))
	if err := r.ParseMultipartForm(8 * 1024 * 1024); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "文件过大或表单解析失败（上限 96MB）")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	fh, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "缺少文件字段 file")
		return
	}
	defer fh.Close()

	version := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(r.FormValue("version"))), "v")
	if version == "" {
		version = strings.TrimPrefix(strings.ToLower(s.version), "v")
	}
	osName := strings.ToLower(strings.TrimSpace(r.FormValue("os")))
	if osName == "" {
		osName = "windows"
	}
	arch := strings.ToLower(strings.TrimSpace(r.FormValue("arch")))
	if arch == "" {
		arch = "amd64"
	}
	if !validAgentOS[osName] || !validAgentArch[arch] {
		writeError(w, http.StatusBadRequest, "不支持的平台："+osName+"/"+arch)
		return
	}
	notes := strings.TrimSpace(r.FormValue("notes"))

	data, err := io.ReadAll(io.LimitReader(fh, maxAgentUploadBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取上传文件失败："+err.Error())
		return
	}
	if len(data) > maxAgentUploadBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "文件过大（上限 96MB）")
		return
	}
	if !validAgentBinary(osName, data) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("文件不是有效的 %s 可执行程序（请上传 scripts/build.ps1 产出的 agentd 二进制）", osName))
		return
	}
	// Soft label check: `-X main.Version=<v>` always leaves the literal in the binary.
	if !bytes.Contains(data, []byte(version)) {
		writeError(w, http.StatusBadRequest, "二进制中找不到版本字符串 "+version+"；请确认版本号与构建参数 -Version 一致")
		return
	}

	sum := sha256.Sum256(data)
	sig := ed25519.Sign(priv, sum[:])
	name := proto.AgentBinaryName(osName, arch)
	if err := os.MkdirAll(s.cfg.AgentUpdateDir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "创建更新目录失败："+err.Error())
		return
	}
	if err := writeFileAtomic(filepath.Join(s.cfg.AgentUpdateDir, name), data, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "保存二进制失败："+err.Error())
		return
	}
	manifest := proto.UpdateManifest{
		Version:          version,
		OS:               osName,
		Arch:             arch,
		Filename:         name,
		SHA256:           hex.EncodeToString(sum[:]),
		SignatureEd25519: hex.EncodeToString(sig),
		DownloadURL:      "/api/v1/agent/download/" + name,
		Notes:            notes,
		PublishedAt:      time.Now().UTC().Format(time.RFC3339),
		Size:             int64(len(data)),
		PublishedBy:      user.Username,
	}
	mb, _ := json.MarshalIndent(manifest, "", "  ")
	if err := writeFileAtomic(s.manifestPath(osName, arch), mb, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "写入 manifest 失败："+err.Error())
		return
	}
	s.archiveRelease(manifest, data)
	s.logger.Info("published agent release", "version", version, "os", osName, "arch", arch, "sha256", manifest.SHA256, "bytes", len(data), "by", user.Username)
	s.broker.BroadcastUsers("agent_release_published", manifest)
	writeJSON(w, http.StatusCreated, manifest)
}

func (s *Server) displayName(user *store.User) string {
	if user.DisplayName != "" {
		return user.DisplayName
	}
	return user.Username
}

// handleActivateAgentRelease promotes an archived release to the current latest
// manifest without re-uploading, letting admins roll back the "latest" channel.
func (s *Server) handleActivateAgentRelease(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		OS      string `json:"os"`
		Arch    string `json:"arch"`
		Version string `json:"version"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	version := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Version)), "v")
	osName := strings.ToLower(strings.TrimSpace(req.OS))
	arch := strings.ToLower(strings.TrimSpace(req.Arch))
	if !validReleaseVersion(version) || !validAgentOS[osName] || !validAgentArch[arch] {
		writeError(w, http.StatusBadRequest, "无效的 os/arch/version 参数")
		return
	}
	hm, err := s.readManifestVersion(osName, arch, version)
	if err != nil || hm == nil {
		writeError(w, http.StatusNotFound, "未找到该历史版本归档")
		return
	}
	binPath := filepath.Join(s.releaseHistoryDir(osName, arch, version), filepath.Base(hm.Filename))
	data, err := os.ReadFile(binPath)
	if err != nil || !validAgentBinary(osName, data) {
		writeError(w, http.StatusNotFound, "历史版本二进制文件不存在或损坏")
		return
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), hm.SHA256) {
		writeError(w, http.StatusConflict, "历史版本二进制 SHA-256 与签名清单不一致，拒绝切换")
		return
	}
	name := proto.AgentBinaryName(osName, arch)
	if err := writeFileAtomic(filepath.Join(s.cfg.AgentUpdateDir, name), data, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	m := *hm
	m.Filename = name
	m.DownloadURL = "/api/v1/agent/download/" + name
	m.PublishedBy = user.Username + " (rollback from history)"
	mb, _ := json.MarshalIndent(m, "", "  ")
	if err := writeFileAtomic(s.manifestPath(osName, arch), mb, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.logger.Info("activated historical release as latest", "version", m.Version, "os", osName, "arch", arch, "by", user.Username)
	s.broker.BroadcastUsers("agent_release_published", m)
	writeJSON(w, http.StatusOK, m)
}

// handleAgentDownloadHistory serves an archived historical binary publicly
// (matching /agent/download/{file}, for agent self-update downloads).
func (s *Server) handleAgentDownloadHistory(w http.ResponseWriter, r *http.Request) {
	osName := strings.ToLower(chi.URLParam(r, "os"))
	arch := strings.ToLower(chi.URLParam(r, "arch"))
	version := strings.TrimPrefix(strings.ToLower(chi.URLParam(r, "version")), "v")
	if !validAgentOS[osName] || !validAgentArch[arch] || !validReleaseVersion(version) {
		writeError(w, http.StatusBadRequest, "invalid platform or version")
		return
	}
	m, err := s.readManifestVersion(osName, arch, version)
	if err != nil || m == nil {
		writeError(w, http.StatusNotFound, "release not found")
		return
	}
	full := filepath.Join(s.releaseHistoryDir(osName, arch, version), filepath.Base(m.Filename))
	if _, err := os.Stat(full); err != nil {
		writeError(w, http.StatusNotFound, "binary not found")
		return
	}
	http.ServeFile(w, r, full)
}

// pushOrQueueUpdate pushes update to one online device or queues it for offline
// auto-delivery on next connect. targetManifest is already validated to exist.
func (s *Server) pushOrQueueUpdate(r *http.Request, user *store.User, d *store.Device, m *proto.UpdateManifest) (status string, err error) {
	if m.Version == d.Version {
		if d.PendingUpdateVersion != "" {
			_ = s.store.SetPendingUpdateVersion(r.Context(), d.ID, "")
		}
		return "already_current", nil
	}
	st := &proto.UpdateProgressPayload{
		Version:   m.Version,
		From:      d.Version,
		UpdatedAt: time.Now().UnixMilli(),
	}
	if !s.hub.IsOnline(d.ID) {
		_ = s.store.SetPendingUpdateVersion(r.Context(), d.ID, m.Version)
		st.Phase = proto.UpdatePhaseQueued
		st.Message = "设备当前离线，已加入上线自动更新队列"
		_ = s.store.SetDeviceUpdateState(r.Context(), d.ID, st)
		s.broadcastUpdateProgress(d, st)
		s.logger.Info("queued agent update for offline device", "device_id", d.ID, "to", m.Version, "by", user.Username)
		return "queued", nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), pushUpdateTimeout)
	defer cancel()
	if err := s.hub.NotifyUpdate(ctx, d.ID, proto.UpdateNotifyPayload{
		Version: m.Version,
		SHA256:  m.SHA256,
		Notes:   m.Notes,
		By:      s.displayName(user),
	}); err != nil {
		// If write failed concurrently with disconnect, queue for next connect.
		_ = s.store.SetPendingUpdateVersion(r.Context(), d.ID, m.Version)
		st.Phase = proto.UpdatePhaseQueued
		st.Message = "推送时连接断开，已转为上线自动补推"
		_ = s.store.SetDeviceUpdateState(r.Context(), d.ID, st)
		s.broadcastUpdateProgress(d, st)
		return "queued", nil
	}
	// Keep PendingUpdateVersion until daemon confirms done (so mid-update drops retry on reconnect).
	_ = s.store.SetPendingUpdateVersion(r.Context(), d.ID, m.Version)
	st.Phase = proto.UpdatePhasePushed
	st.Progress = 1
	st.Message = "已向在线执行端下发更新指令 v" + m.Version
	_ = s.store.SetDeviceUpdateState(r.Context(), d.ID, st)
	s.broadcastUpdateProgress(d, st)
	s.logger.Info("pushed agent update to device", "device_id", d.ID, "from", d.Version, "to", m.Version, "by", user.Username)
	return "pushed", nil
}

func (s *Server) broadcastUpdateProgress(d *store.Device, st *proto.UpdateProgressPayload) {
	s.broker.BroadcastUsers("device_update_progress", map[string]any{
		"device_id":   d.ID,
		"device_name": d.Name,
		"phase":       st.Phase,
		"version":     st.Version,
		"from":        st.From,
		"message":     st.Message,
		"progress":    st.Progress,
		"updated_at":  st.UpdatedAt,
	})
}

// onAgentRegisteredForUpdate auto-delivers any queued offline update once the
// device comes online (and reconciles pending version after self-update).
func (s *Server) onAgentRegisteredForUpdate(device *store.Device, reg proto.RegisterPayload) {
	latest, err := s.store.GetDeviceByID(context.Background(), device.ID)
	if err != nil {
		return
	}
	if latest.PendingUpdateVersion == "" {
		// Self-heal stale non-terminal progress (e.g. upgraded from a pre-1.4.0
		// binary that never reported phase=done) once the agent is online on it.
		if st := latest.UpdateState; st != nil && st.Phase != proto.UpdatePhaseDone && st.Phase != proto.UpdatePhaseFailed &&
			st.Version != "" && st.Version == reg.AgentVersion && st.Version != st.From {
			done := *st
			done.Phase = proto.UpdatePhaseDone
			done.Progress = 100
			done.Message = "已成功更新并连接到服务器（v" + reg.AgentVersion + "）"
			done.UpdatedAt = time.Now().UnixMilli()
			_ = s.store.SetDeviceUpdateState(context.Background(), device.ID, &done)
			s.broadcastUpdateProgress(latest, &done)
		}
		return
	}
	pending := latest.PendingUpdateVersion
	if pending == reg.AgentVersion {
		_ = s.store.SetPendingUpdateVersion(context.Background(), device.ID, "")
		fromVer := latest.Version
		if latest.UpdateState != nil && latest.UpdateState.From != "" {
			fromVer = latest.UpdateState.From
		}
		st := &proto.UpdateProgressPayload{
			Phase: proto.UpdatePhaseDone, Version: reg.AgentVersion, From: fromVer,
			Message: "已成功更新并连接到服务器（v" + reg.AgentVersion + "）", Progress: 100,
			UpdatedAt: time.Now().UnixMilli(),
		}
		_ = s.store.SetDeviceUpdateState(context.Background(), device.ID, st)
		s.broadcastUpdateProgress(latest, st)
		return
	}
	m, err := s.readManifestVersion(latest.OS, latest.Arch, pending)
	if err != nil || m == nil {
		s.logger.Warn("queued update version no longer exists; clearing pending", "device_id", device.ID, "version", pending)
		_ = s.store.SetPendingUpdateVersion(context.Background(), device.ID, "")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pushUpdateTimeout)
	err = s.hub.NotifyUpdate(ctx, device.ID, proto.UpdateNotifyPayload{
		Version: m.Version, SHA256: m.SHA256, Notes: m.Notes, By: "auto-queue (上线补推)",
	})
	cancel()
	if err != nil {
		s.logger.Warn("auto-push queued update failed; keeping pending", "device_id", device.ID, "err", err)
		return
	}
	st := &proto.UpdateProgressPayload{
		Phase: proto.UpdatePhasePushed, Version: m.Version, From: latest.Version,
		Message: "设备上线，已自动补推排队版本 v" + m.Version, Progress: 1, UpdatedAt: time.Now().UnixMilli(),
	}
	_ = s.store.SetDeviceUpdateState(context.Background(), device.ID, st)
	s.broadcastUpdateProgress(latest, st)
	s.logger.Info("auto-pushed queued update on agent online", "device_id", device.ID, "to", m.Version)
}

// handlePushDeviceUpdate pushes an optional target version (default: latest) to
// one device; offline devices are queued and return 200 {queued:true}.
func (s *Server) handlePushDeviceUpdate(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanManage() {
		writeError(w, http.StatusForbidden, "需要 owner 权限才能向设备推送更新")
		return
	}
	var req struct {
		Version string `json:"version"`
	}
	if r.ContentLength != 0 {
		_ = decodeJSONAllowEmpty(r, &req)
	}
	m, err := s.readManifestVersion(d.OS, d.Arch, req.Version)
	if err != nil || m == nil {
		writeError(w, http.StatusConflict, "未找到指定的执行端版本（请先发布或检查历史版本归档）")
		return
	}
	status, err := s.pushOrQueueUpdate(r, user, d, m)
	if err != nil {
		writeError(w, http.StatusBadGateway, "推送失败："+err.Error())
		return
	}
	resp := map[string]any{
		"ok":        true,
		"device_id": d.ID,
		"from":      d.Version,
		"to":        m.Version,
	}
	if status == "already_current" {
		resp["already_current"] = true
	} else if status == "queued" {
		resp["queued"] = true
	}
	s.broker.BroadcastUsers("device_update_pushed", map[string]any{
		"device_id": d.ID, "device": d.Name, "from": d.Version, "to": m.Version, "by": user.Username,
	})
	writeJSON(w, http.StatusOK, resp)
}

// handlePushUpdateAll pushes latest (or body version) to devices the caller can
// manage; optional body {device_ids: [...], version: "x.y.z"} filters/sets target.
// Offline devices are queued rather than skipped.
func (s *Server) handlePushUpdateAll(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	var req struct {
		DeviceIDs []string `json:"device_ids"`
		Version   string   `json:"version"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONAllowEmpty(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}
	filterIDs := map[string]bool{}
	for _, id := range req.DeviceIDs {
		filterIDs[id] = true
	}

	devices, err := s.store.ListDevicesForUser(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	manifests := map[string]*proto.UpdateManifest{}
	var reached, queued, alreadyCurrent []string
	var target string
	for _, d := range devices {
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
		key := osName + "/" + arch
		m, cached := manifests[key]
		if !cached {
			m, _ = s.readManifestVersion(osName, arch, req.Version)
			manifests[key] = m
		}
		if m == nil {
			continue
		}
		status, err := s.pushOrQueueUpdate(r, user, &d, m)
		if err != nil {
			continue
		}
		switch status {
		case "already_current":
			alreadyCurrent = append(alreadyCurrent, d.Name)
		case "queued":
			queued = append(queued, d.Name)
		case "pushed":
			reached = append(reached, d.Name)
		}
		target = m.Version
	}

	if reached == nil {
		reached = []string{}
	}
	if queued == nil {
		queued = []string{}
	}
	if alreadyCurrent == nil {
		alreadyCurrent = []string{}
	}
	if len(reached) == 0 && len(queued) == 0 && len(alreadyCurrent) == 0 {
		writeError(w, http.StatusConflict, "没有可推送的设备：请确认目标版本已发布且你有设备 owner 权限")
		return
	}
	s.broker.BroadcastUsers("device_update_pushed", map[string]any{
		"to": target, "by": user.Username, "count": len(reached) + len(queued), "device": "all",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"to":              target,
		"reached":         reached,
		"queued":          queued,
		"already_current": alreadyCurrent,
	})
}
