package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
)

const (
	maxUploadFileBytes  = 20 * 1024 * 1024 // 20MB per file
	maxUploadImageBytes = 12 * 1024 * 1024 // 12MB per image
	maxMessageFiles     = 8
)

var allowedImageMIMEs = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
	"image/bmp":  true,
}

func (s *Server) uploadRootDir() string {
	if s.cfg.UploadDir != "" {
		return s.cfg.UploadDir
	}
	base := s.cfg.AgentUpdateDir
	if base != "" {
		// data/updates -> data/uploads
		return filepath.Join(filepath.Dir(base), "uploads")
	}
	if strings.HasPrefix(s.cfg.DatabaseURL, "sqlite://") {
		p := strings.TrimPrefix(s.cfg.DatabaseURL, "sqlite://")
		if !strings.HasPrefix(p, ":memory:") && !strings.HasPrefix(p, "file:") {
			return filepath.Join(filepath.Dir(p), "uploads")
		}
	}
	return "./data/uploads"
}

// handleUploadAttachment accepts multipart/form-data (field "file", optional "session_id")
// or application/json {name, mime, data_base64, session_id}.
func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var (
		name      string
		mimeType  string
		sessionID string
		data      []byte
		err       error
	)

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadFileBytes+(2*1024*1024))
		if err := r.ParseMultipartForm(8 * 1024 * 1024); err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "文件过大或表单解析失败（单个文件最大 20MB）")
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		sessionID = strings.TrimSpace(r.FormValue("session_id"))
		fh, fhHeader, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "缺少文件字段 file")
			return
		}
		defer fh.Close()
		name = sanitizeUploadName(fhHeader.Filename)
		data, err = io.ReadAll(io.LimitReader(fh, maxUploadFileBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取上传文件失败："+err.Error())
			return
		}
	} else {
		var req struct {
			Name       string `json:"name"`
			MIME       string `json:"mime"`
			DataBase64 string `json:"data_base64"`
			SessionID  string `json:"session_id"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadFileBytes*2)
		defer r.Body.Close()
		if err := json.NewDecoder(io.LimitReader(r.Body, maxUploadFileBytes*2)).Decode(&req); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "文件过大（单个文件最大 20MB）")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		name = sanitizeUploadName(req.Name)
		mimeType = strings.ToLower(strings.TrimSpace(strings.Split(req.MIME, ";")[0]))
		sessionID = strings.TrimSpace(req.SessionID)
		data, err = decodeBase64Flexible(req.DataBase64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "data_base64 解码失败")
			return
		}
	}

	if sessionID != "" {
		if _, _, _, ok := s.loadSessionAccess(w, r, sessionID); !ok {
			return
		}
	}

	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "文件内容为空")
		return
	}
	if name == "" {
		name = "file"
	}

	mimeType = detectUploadMIME(name, mimeType, data)
	isImage := allowedImageMIMEs[mimeType]
	kind := "file"
	maxAllowed := maxUploadFileBytes
	if isImage {
		kind = "image"
		maxAllowed = maxUploadImageBytes
	}
	if len(data) > maxAllowed {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件超过大小上限（%dMB）", maxAllowed/(1024*1024)))
		return
	}

	id := auth.NewID("att")
	dir := filepath.Join(s.uploadRootDir(), time.Now().Format("2006-01"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "无法创建上传目录："+err.Error())
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	if len(ext) > 10 {
		ext = ""
	}
	fullPath := filepath.Join(dir, id+ext)
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "保存文件失败："+err.Error())
		return
	}

	sum := sha256.Sum256(data)
	att := &store.Attachment{
		ID:          id,
		UserID:      user.ID,
		SessionID:   sessionID,
		Kind:        kind,
		Name:        name,
		MIME:        mimeType,
		Size:        int64(len(data)),
		SHA256:      hex.EncodeToString(sum[:]),
		StoragePath: fullPath,
		CreatedAt:   time.Now().UnixMilli(),
	}

	if isImage {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			att.Width = cfg.Width
			att.Height = cfg.Height
			att.ThumbPath = makeThumbnail(fullPath, dir, id)
		}
	} else if isLikelyText(name, mimeType, data) {
		att.TextPreview = buildTextPreview(data, 4*1024)
	}

	if err := s.store.CreateAttachment(r.Context(), att); err != nil {
		_ = os.Remove(fullPath)
		writeError(w, http.StatusInternalServerError, "记录附件失败："+err.Error())
		return
	}
	att.URL = "/api/v1/attachments/" + att.ID
	if att.Kind == "image" {
		att.ThumbURL = att.URL + "?thumb=1"
	}
	writeJSON(w, http.StatusCreated, att)
}

// handleDownloadAttachment serves the original attachment (or thumbnail) inline/attachment.
func (s *Server) handleDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	att, err := s.store.GetAttachment(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "附件不存在")
		return
	}
	if !s.canAccessAttachment(r, att) {
		writeError(w, http.StatusForbidden, "无权访问该附件")
		return
	}

	path := att.StoragePath
	serveMIME := att.MIME
	if r.URL.Query().Get("thumb") == "1" && att.ThumbPath != "" {
		if _, err := os.Stat(att.ThumbPath); err == nil {
			path = att.ThumbPath
			serveMIME = "image/jpeg"
		}
	}
	if path == "" {
		writeError(w, http.StatusNotFound, "附件文件不存在")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "附件文件不存在")
		return
	}
	defer f.Close()

	if serveMIME == "" {
		serveMIME = "application/octet-stream"
	}
	w.Header().Set("Content-Type", serveMIME)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox default-src 'none'; img-src 'self'; style-src 'unsafe-inline'")
	disposition := "attachment"
	// Only raster images are rendered inline in the browser; all other files download to avoid active-content XSS.
	if att.Kind == "image" && r.URL.Query().Get("download") != "1" {
		disposition = "inline"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": att.Name}))
	http.ServeContent(w, r, att.Name, time.UnixMilli(att.CreatedAt), f)
}

func (s *Server) canAccessAttachment(r *http.Request, att *store.Attachment) bool {
	u := currentUser(r)
	if u == nil {
		return false
	}
	if att.UserID == u.ID {
		return true
	}
	if att.SessionID != "" {
		cs, err := s.store.GetChatSession(r.Context(), att.SessionID)
		if err == nil && cs != nil {
			if cs.UserID == u.ID {
				return true
			}
			if d, err := s.store.GetDeviceByID(r.Context(), cs.DeviceID); err == nil && d != nil {
				if role, ok := s.store.GetUserDeviceRole(r.Context(), u, d); ok && role.CanManage() {
					return true
				}
			}
		}
	}
	return false
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, ","); strings.HasPrefix(s, "data:") && idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func sanitizeUploadName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			return -1
		}
		return r
	}, name)
	if name == "." || name == ".." {
		return "file"
	}
	runes := []rune(name)
	if len(runes) > 120 {
		ext := filepath.Ext(name)
		runes = runes[:110]
		name = string(runes) + ext
	}
	return name
}

func detectUploadMIME(name, fallback string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".svg":
		return "image/svg+xml"
	case ".md", ".markdown":
		return "text/markdown; charset=utf-8"
	case ".txt", ".log":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	case ".go", ".py", ".js", ".ts", ".tsx", ".jsx", ".java", ".c", ".cpp", ".h", ".rs", ".css", ".html", ".xml", ".yaml", ".yml", ".toml", ".sql", ".sh", ".ps1":
		return "text/plain; charset=utf-8"
	}
	if len(data) > 0 {
		sniff := data
		if len(sniff) > 512 {
			sniff = sniff[:512]
		}
		m := http.DetectContentType(sniff)
		if strings.HasPrefix(m, "image/") || strings.HasPrefix(m, "text/") || m == "application/pdf" {
			return m
		}
	}
	if fallback != "" {
		return fallback
	}
	return "application/octet-stream"
}

func isLikelyText(name, mimeType string, data []byte) bool {
	if strings.HasPrefix(mimeType, "text/") || mimeType == "application/json" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".txt", ".md", ".markdown", ".json", ".csv", ".tsv", ".log", ".yaml", ".yml", ".toml", ".ini", ".conf", ".go", ".py", ".js", ".ts", ".tsx", ".jsx", ".java", ".c", ".cpp", ".h", ".hpp", ".cs", ".rs", ".rb", ".php", ".css", ".scss", ".html", ".xml", ".sql", ".sh", ".bash", ".ps1", ".bat", ".gitignore":
		return true
	}
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	return !bytes.Contains(sample, []byte{0})
}

func buildTextPreview(data []byte, maxBytes int) string {
	cut := data
	if len(cut) > maxBytes {
		cut = cut[:maxBytes]
		if idx := bytes.LastIndexByte(cut, '\n'); idx > maxBytes/2 {
			cut = cut[:idx]
		}
	}
	text := string(bytes.ToValidUTF8(cut, []byte("")))
	text = strings.ToValidUTF8(text, "")
	if len(data) > len(cut) {
		text += "\n... (内容过长已截断，完整文件已保存) ..."
	}
	return text
}

// makeThumbnail scales images larger than 720px using ApproxBiLinear and saves JPEG.
func makeThumbnail(srcPath, dir, id string) string {
	f, err := os.Open(srcPath)
	if err != nil {
		return ""
	}
	img, _, err := image.Decode(f)
	_ = f.Close()
	if err != nil {
		return ""
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	maxDim := 720
	if w <= maxDim && h <= maxDim {
		return ""
	}
	var nw, nh int
	if w >= h {
		nw = maxDim
		nh = max(1, h*maxDim/w)
	} else {
		nh = maxDim
		nw = max(1, w*maxDim/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)

	thumbPath := filepath.Join(dir, id+"_thumb.jpg")
	tf, err := os.Create(thumbPath)
	if err != nil {
		return ""
	}
	defer tf.Close()
	if err := jpeg.Encode(tf, dst, &jpeg.Options{Quality: 85}); err != nil {
		_ = os.Remove(thumbPath)
		return ""
	}
	return thumbPath
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
