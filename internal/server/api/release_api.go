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

// AgentRelease is a published manifest plus whether its artifact is present.
type AgentRelease struct {
	proto.UpdateManifest
	Available bool `json:"available"`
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
	entries, err := os.ReadDir(s.cfg.AgentUpdateDir)
	if err != nil {
		return []AgentRelease{}
	}
	var out []AgentRelease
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
		out = append(out, AgentRelease{UpdateManifest: m, Available: statErr == nil})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OS != out[j].OS {
			return out[i].OS < out[j].OS
		}
		return out[i].Arch < out[j].Arch
	})
	if out == nil {
		out = []AgentRelease{}
	}
	return out
}

// handleListReleases reports published agent builds and signing status. Any
// authenticated user may read it so device owners can see which build is
// available for their devices; publishing stays admin-only.
func (s *Server) handleListReleases(w http.ResponseWriter, r *http.Request) {
	_, keyConfigured := s.loadSigningKey()
	writeJSON(w, http.StatusOK, map[string]any{
		"server_version":         s.version,
		"signing_key_configured": keyConfigured,
		"public_key":             s.updatePublicKey(),
		"releases":               s.listReleases(),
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

// handlePushDeviceUpdate tells one online daemon to self-update to the
// published build for its platform. The daemon verifies the signature locally,
// swaps its binary, relaunches, and re-registers with the new version.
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
	if !s.hub.IsOnline(d.ID) {
		writeError(w, http.StatusConflict, "设备离线，无法推送；设备上线后会在 45 秒内自动检查更新")
		return
	}
	m, err := s.readManifest(d.OS, d.Arch)
	if err != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("尚未发布 %s/%s 平台的执行端，请先上传发布", d.OS, d.Arch))
		return
	}
	if m.Version == d.Version {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device_id": d.ID, "from": d.Version, "to": m.Version, "already_current": true})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pushUpdateTimeout)
	defer cancel()
	if err := s.hub.NotifyUpdate(ctx, d.ID, proto.UpdateNotifyPayload{
		Version: m.Version,
		SHA256:  m.SHA256,
		Notes:   m.Notes,
		By:      s.displayName(user),
	}); err != nil {
		writeError(w, http.StatusBadGateway, "推送失败："+err.Error())
		return
	}
	s.logger.Info("pushed agent update to device", "device_id", d.ID, "from", d.Version, "to", m.Version, "by", user.Username)
	s.broker.BroadcastUsers("device_update_pushed", map[string]any{
		"device_id": d.ID,
		"device":    d.Name,
		"from":      d.Version,
		"to":        m.Version,
		"by":        user.Username,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "device_id": d.ID, "from": d.Version, "to": m.Version})
}

// handlePushUpdateAll pushes the latest published build to every online device
// the caller owns, grouped by platform, and reports which devices were reached.
func (s *Server) handlePushUpdateAll(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	devices, err := s.store.ListDevicesForUser(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	manifests := map[string]*proto.UpdateManifest{}
	var reached, skipped []string
	var target string
	for _, d := range devices {
		if !s.hub.IsOnline(d.ID) {
			continue
		}
		role, ok := s.store.GetUserDeviceRole(r.Context(), user, &d)
		if !ok || !role.CanManage() {
			continue
		}
		key := d.OS + "/" + d.Arch
		m, okm := manifests[key]
		if !okm {
			m, err = s.readManifest(d.OS, d.Arch)
			if err != nil {
				manifests[key] = nil
				continue
			}
			manifests[key] = m
		}
		if m == nil {
			continue
		}
		if m.Version == d.Version {
			skipped = append(skipped, d.Name)
			continue
		}
		target = m.Version
		ctx, cancel := context.WithTimeout(r.Context(), pushUpdateTimeout)
		err := s.hub.NotifyUpdate(ctx, d.ID, proto.UpdateNotifyPayload{
			Version: m.Version,
			SHA256:  m.SHA256,
			Notes:   m.Notes,
			By:      s.displayName(user),
		})
		cancel()
		if err != nil {
			s.logger.Warn("push update failed", "device_id", d.ID, "err", err)
			continue
		}
		reached = append(reached, d.Name)
		s.logger.Info("pushed agent update to device", "device_id", d.ID, "from", d.Version, "to", m.Version, "by", user.Username)
	}
	if len(reached) == 0 && len(skipped) == 0 {
		writeError(w, http.StatusConflict, "没有可推送的在线设备：请确认已发布执行端且设备有更新可用")
		return
	}
	if reached == nil {
		reached = []string{}
	}
	if skipped == nil {
		skipped = []string{}
	}
	s.broker.BroadcastUsers("device_update_pushed", map[string]any{
		"to":     target,
		"by":     user.Username,
		"count":  len(reached),
		"device": "all",
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "to": target, "reached": reached, "already_current": skipped})
}
