package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

const (
	attachmentUploadDirName = "remote-agent-uploads"
	maxAttachmentPushBytes  = 20 * 1024 * 1024
	// Each fs.write_base64 chunk stays well below the daemon's 2MB append limit
	// and the 4MB WebSocket frame cap (base64 of 1.8MB is ~2.35MB).
	attachmentChunkRawBytes = 1800 * 1024
)

// attachmentSafeFileName builds a collision-free, cross-platform safe file name
// (always prefixed with an attachment ID fragment so names like ".env" or "CON"
// never trigger sensitive-file or reserved-name guards).
func attachmentSafeFileName(name, id string) string {
	safe := sanitizeUploadNameForPath(strings.TrimSpace(name))
	for strings.Contains(safe, "..") {
		safe = strings.ReplaceAll(safe, "..", "_")
	}
	safe = strings.Trim(safe, ".- ")
	if safe == "" {
		safe = "file.bin"
	}
	ext := strings.ToLower(filepath.Ext(safe))
	if len(ext) > 16 {
		ext = ""
	}
	stem := strings.Trim(strings.TrimSuffix(safe, filepath.Ext(safe)), ".- ")
	if stem == "" {
		stem = "file"
	}
	stemRunes := []rune(stem)
	if len(stemRunes) > 96 {
		stem = string(stemRunes[:96])
	}
	prefix := "att"
	idRunes := []rune(strings.TrimSpace(id))
	if len(idRunes) > 0 {
		if len(idRunes) > 12 {
			idRunes = idRunes[:12]
		}
		prefix = sanitizeUploadNameForPath(string(idRunes))
	}
	safe = prefix + "-" + stem + ext
	return strings.Trim(safe, ". ")
}

// writeAttachmentViaFS writes a complete file to the remote device through
// fs.write_base64 (single atomic write for small files, chunked .part + rename
// for large files). Works identically on Windows and Linux and respects the
// daemon's directory whitelist, project scoping, approval policy and audit.
func writeAttachmentViaFS(ctx context.Context, call func(tool string, args []byte) (*store.ToolCallRecord, error), relTarget, safeName string, raw []byte) (string, error) {
	writeChunk := func(relPath string, piece []byte, appendMode bool) (*store.ToolCallRecord, error) {
		args, _ := json.Marshal(proto.FSWriteBase64Args{
			Path:          relPath,
			ContentBase64: base64.StdEncoding.EncodeToString(piece),
			Overwrite:     true,
			Append:        appendMode,
		})
		rec, err := call(proto.ToolFSWriteBase64, args)
		if err != nil {
			return rec, err
		}
		if rec == nil {
			return nil, errors.New("设备未返回写入结果")
		}
		if rec.Status != proto.CallStatusSucceeded {
			return rec, attachmentToolError(rec)
		}
		return rec, nil
	}

	if len(raw) <= attachmentChunkRawBytes {
		rec, err := writeChunk(relTarget, raw, false)
		if err != nil {
			return "", err
		}
		if p := extractFSPath(rec, "path"); p != "" {
			return p, nil
		}
		return relTarget, nil
	}

	relPart := relTarget + ".part"
	partAbs := ""
	for off := 0; off < len(raw); off += attachmentChunkRawBytes {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		end := off + attachmentChunkRawBytes
		if end > len(raw) {
			end = len(raw)
		}
		rec, err := writeChunk(relPart, raw[off:end], off > 0)
		if err != nil {
			removeArgs, _ := json.Marshal(proto.FSRemoveArgs{Path: relPart})
			if _, rmErr := call(proto.ToolFSRemove, removeArgs); rmErr != nil {
				slog.Debug("attachment partial cleanup failed", "err", rmErr)
			}
			return "", fmt.Errorf("分块写入中断（已写入 %d/%d 字节）：%w", off, len(raw), err)
		}
		if partAbs == "" {
			partAbs = extractFSPath(rec, "path")
		}
	}

	renameArgs, _ := json.Marshal(proto.FSRenameArgs{Path: relPart, NewPath: safeName})
	rec, err := call(proto.ToolFSRename, renameArgs)
	if err != nil {
		return "", err
	}
	if rec == nil || rec.Status != proto.CallStatusSucceeded {
		return "", attachmentToolError(rec)
	}
	if p := extractFSPath(rec, "new_path", "path"); p != "" {
		return p, nil
	}
	if partAbs != "" {
		return strings.TrimSuffix(partAbs, ".part"), nil
	}
	return relTarget, nil
}

func attachmentToolError(rec *store.ToolCallRecord) error {
	if rec == nil {
		return errors.New("写入工具无响应")
	}
	msg := strings.TrimSpace(rec.ErrorText)
	if msg == "" {
		msg = strings.TrimSpace(rec.OutputText)
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	switch rec.Status {
	case proto.CallStatusDenied:
		if msg != "" {
			return fmt.Errorf("设备策略或审批拒绝写入（%s）", msg)
		}
		return errors.New("设备策略或审批拒绝写入")
	case proto.CallStatusTimeout:
		return errors.New("写入远程设备超时")
	}
	if msg != "" {
		return errors.New(msg)
	}
	return fmt.Errorf("写入失败（状态 %s）", rec.Status)
}

func extractFSPath(rec *store.ToolCallRecord, keys ...string) string {
	if rec == nil {
		return ""
	}
	candidates := [][]byte{rec.RawOutput, []byte(rec.OutputText)}
	for _, raw := range candidates {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var fields map[string]any
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		for _, k := range keys {
			if v, ok := fields[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

// pushAttachmentToDevice writes bytes to the remote device's execution directory
// (`remote-agent-uploads/<id>-<name>` under the device's default root, or project
// root for project sessions) and returns its resolved absolute path.
func (c *Coordinator) pushAttachmentToDevice(ctx context.Context, user *store.User, device *store.Device, sessionID string, raw []byte, a *store.Attachment) (string, error) {
	if device == nil || a == nil {
		return "", errors.New("目标设备无效")
	}
	if user == nil {
		return "", errors.New("缺少执行用户")
	}
	if !c.hub.IsOnline(device.ID) {
		return "", errors.New("远程设备当前不在线")
	}
	if len(raw) > maxAttachmentPushBytes {
		return "", fmt.Errorf("文件超过 %dMB 下发上限", maxAttachmentPushBytes/(1024*1024))
	}
	safeName := attachmentSafeFileName(a.Name, a.ID)
	relTarget := attachmentUploadDirName + "/" + safeName
	call := func(tool string, args []byte) (*store.ToolCallRecord, error) {
		callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		return c.ExecuteTool(callCtx, user, device, sessionID, tool, args)
	}
	return writeAttachmentViaFS(ctx, call, relTarget, safeName, raw)
}

// pushAttachmentToSandbox places bytes directly into the session's FreeHand
// sandbox workspace on the server host, which is bind-mounted into the sandbox
// container at /fhdata/workspace/<sessionID>. No container exec is needed and
// files appear immediately (including before the container first starts).
func pushAttachmentToSandbox(m *freeHandManager, sessionID string, raw []byte, a *store.Attachment) (string, error) {
	if m == nil || m.rootDir == "" {
		return "", errors.New("沙箱工作目录未初始化")
	}
	if !safeFreeHandID.MatchString(sessionID) {
		return "", errors.New("无效的会话 ID")
	}
	if a == nil {
		return "", errors.New("附件无效")
	}
	if len(raw) > maxAttachmentPushBytes {
		return "", fmt.Errorf("文件超过 %dMB 下发上限", maxAttachmentPushBytes/(1024*1024))
	}
	safeName := attachmentSafeFileName(a.Name, a.ID)
	hostDir := filepath.Join(m.workspaceDir(sessionID), attachmentUploadDirName)
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(hostDir, ".upload-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err = tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err = tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tmpName, filepath.Join(hostDir, safeName)); err != nil {
		return "", err
	}
	return path.Join("/fhdata/workspace", sessionID, attachmentUploadDirName, safeName), nil
}

func readAttachmentRaw(a *store.Attachment) ([]byte, error) {
	if a == nil || strings.TrimSpace(a.StoragePath) == "" {
		return nil, errors.New("附件文件不存在")
	}
	st, err := os.Stat(a.StoragePath)
	if err != nil {
		return nil, errors.New("附件文件已被清理或不可读")
	}
	if st.IsDir() {
		return nil, errors.New("附件路径不是文件")
	}
	if st.Size() > maxAttachmentPushBytes {
		return nil, fmt.Errorf("文件超过 %dMB 下发上限", maxAttachmentPushBytes/(1024*1024))
	}
	return os.ReadFile(a.StoragePath)
}

func attachmentPreviewText(a *store.Attachment, raw []byte, readFull bool) string {
	tb := a.TextPreview
	if readFull && len(raw) > 0 && len(raw) <= 4*1024*1024 && isTextLikeContent(a.MIME, raw) {
		tb = string(bytes.ToValidUTF8(truncateAtNewline(raw, 120*1024), []byte("")))
	}
	return tb
}

func attachmentImageB64(a *store.Attachment) (string, string) {
	p := a.StoragePath
	mimeType := a.MIME
	if a.ThumbPath != "" {
		if _, err := os.Stat(a.ThumbPath); err == nil {
			p = a.ThumbPath
			mimeType = "image/jpeg"
		}
	}
	if strings.HasSuffix(strings.ToLower(p), ".jpg") || strings.HasSuffix(strings.ToLower(p), ".jpeg") {
		mimeType = "image/jpeg"
	} else if mimeType == "" {
		mimeType = "image/png"
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return "", mimeType
	}
	return base64.StdEncoding.EncodeToString(raw), mimeType
}

func formatAttachmentSize(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	if size < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(size)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(size)/(1024*1024))
}

// buildAttachmentLLMParts builds OpenAI content parts for classic-engine turns
// and ensures current-turn attachments are actually written onto the remote
// device filesystem (cross-platform, chunked, project/whitelist aware) with
// their exact absolute paths or explicit failure reasons reported to the model.
func (c *Coordinator) buildAttachmentLLMParts(ctx context.Context, atts []store.Attachment, imageBudget *int, device *store.Device, user *store.User, session *store.ChatSession, pushToDevice bool) []map[string]any {
	var parts []map[string]any
	var remoteSaved, remoteFailed []string
	sessionID := ""
	if session != nil {
		sessionID = session.ID
	}

	for i := range atts {
		a := &atts[i]
		raw, readErr := readAttachmentRaw(a)
		if a.Kind == "image" {
			if b64, mimeType := attachmentImageB64(a); b64 != "" && (imageBudget == nil || *imageBudget > 0) {
				if imageBudget != nil {
					*imageBudget--
				}
				parts = append(parts, map[string]any{
					"type": "image_url",
					"image_url": map[string]any{
						"url": "data:" + mimeType + ";base64," + b64,
					},
				})
			}
			if pushToDevice {
				if readErr != nil {
					remoteFailed = append(remoteFailed, fmt.Sprintf("%s（%s）", a.Name, readErr.Error()))
				} else if rp, err := c.pushAttachmentToDevice(ctx, user, device, sessionID, raw, a); err != nil {
					remoteFailed = append(remoteFailed, fmt.Sprintf("%s（%s）", a.Name, err.Error()))
				} else {
					parts = append(parts, map[string]any{
						"type": "text",
						"text": fmt.Sprintf("图片附件「%s」的原图也已写入远程设备，绝对路径：%s", a.Name, rp),
					})
				}
			}
			continue
		}

		textBody := attachmentPreviewText(a, raw, pushToDevice)
		if textBody != "" {
			parts = append(parts, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("### 用户上传的文件附件内容：%s (%s, %s)\n```\n%s\n```", a.Name, a.MIME, formatAttachmentSize(a.Size), textBody),
			})
		}
		if pushToDevice {
			if readErr != nil {
				remoteFailed = append(remoteFailed, fmt.Sprintf("%s（%s）", a.Name, readErr.Error()))
			} else if rp, err := c.pushAttachmentToDevice(ctx, user, device, sessionID, raw, a); err == nil && rp != "" {
				remoteSaved = append(remoteSaved, fmt.Sprintf("%s → %s", a.Name, rp))
			} else if err != nil {
				remoteFailed = append(remoteFailed, fmt.Sprintf("%s（%s）", a.Name, err.Error()))
			}
		} else if textBody == "" && a.Kind != "image" {
			parts = append(parts, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("[历史附件 %s (%s, %s) 无文本预览；仅在本次上传时已同步到设备，如需重新读取请让用户重新上传或在设备上查找。]", a.Name, a.MIME, formatAttachmentSize(a.Size)),
			})
		}
	}

	if len(remoteSaved) > 0 {
		parts = append(parts, map[string]any{
			"type": "text",
			"text": "【重要】以下用户上传的文件已完整写入远程设备（与 shell_exec / fs_* 工具同一台机器、同一文件系统），请直接使用下面的绝对路径通过工具读取或处理，不要到其他目录猜测文件名：\n- " + strings.Join(remoteSaved, "\n- "),
		})
	}
	if len(remoteFailed) > 0 {
		parts = append(parts, map[string]any{
			"type": "text",
			"text": "【注意】以下附件未能写入远程设备文件系统：\n- " + strings.Join(remoteFailed, "\n- ") + "\n若用户要求在远程设备上用命令/脚本处理这些文件，请明确告知写入未成功及原因，不要假装设备上已有该文件（文本预览内容仍可直接参考）。",
		})
	}
	return parts
}

// buildFreeHandAttachmentDelivery syncs attachments into FreeHand's active bash
// execution environment (remote device OR server sandbox workspace) and returns
// both the text block appended to the user message and vision images.
func (c *Coordinator) buildFreeHandAttachmentDelivery(ctx context.Context, m *freeHandManager, user *store.User, device *store.Device, session *store.ChatSession, target string, atts []store.Attachment, maxImages int) (string, []map[string]string) {
	images := make([]map[string]string, 0, min(len(atts), maxImages))
	if len(atts) == 0 {
		return "", images
	}
	sessionID := ""
	if session != nil {
		sessionID = session.ID
	}
	inSandbox := target == TargetSandbox
	envLabel := "远程设备（当前 bash 执行环境）"
	if inSandbox {
		envLabel = "服务端沙箱容器（当前 bash 执行环境，非远程设备文件系统）"
	}

	var blocks, savedLines, failedLines []string
	for i := range atts {
		a := &atts[i]
		raw, readErr := readAttachmentRaw(a)
		if a.Kind == "image" {
			if b64, _ := attachmentImageB64(a); b64 != "" && len(images) < maxImages {
				images = append(images, map[string]string{"b64": b64})
			}
		} else {
			tb := attachmentPreviewText(a, raw, true)
			if tb != "" {
				blocks = append(blocks, fmt.Sprintf("### 附件内容预览：%s (%s, %s)\n```\n%s\n```", a.Name, a.MIME, formatAttachmentSize(a.Size), tb))
			}
		}

		var savedPath string
		var pushErr error
		switch {
		case readErr != nil:
			pushErr = readErr
		case inSandbox:
			savedPath, pushErr = pushAttachmentToSandbox(m, sessionID, raw, a)
		default:
			if device == nil {
				pushErr = errors.New("目标设备无效")
			} else {
				savedPath, pushErr = c.pushAttachmentToDevice(ctx, user, device, sessionID, raw, a)
			}
		}
		kindLabel := "文件"
		if a.Kind == "image" {
			kindLabel = "图片原图"
		}
		if pushErr == nil && savedPath != "" {
			savedLines = append(savedLines, fmt.Sprintf("- %s「%s」（%s）已写入：%s", kindLabel, a.Name, formatAttachmentSize(a.Size), savedPath))
		} else if pushErr != nil {
			extra := ""
			if a.Kind != "image" && attachmentPreviewText(a, raw, false) != "" {
				extra = "（上方文本预览仍可参考）"
			}
			failedLines = append(failedLines, fmt.Sprintf("- 「%s」未能写入：%s%s", a.Name, pushErr.Error(), extra))
		}
	}

	var out strings.Builder
	if len(blocks) > 0 {
		out.WriteString("\n\n")
		out.WriteString(strings.Join(blocks, "\n\n"))
	}
	out.WriteString(fmt.Sprintf("\n\n### 附件落盘位置（%s）\n", envLabel))
	if len(savedLines) > 0 {
		out.WriteString("以下附件已完整写入当前 bash 执行环境，**直接用下面的绝对路径处理**（例如 ls / cat / python / file 等），不要去其他目录猜测查找：\n")
		out.WriteString(strings.Join(savedLines, "\n"))
		out.WriteByte('\n')
	}
	if len(failedLines) > 0 {
		out.WriteString("以下附件未能落盘到执行环境：\n")
		out.WriteString(strings.Join(failedLines, "\n"))
		out.WriteString("\n若用户要求用命令处理未落盘的文件，请如实告知用户文件未能写入执行环境及原因。\n")
	}
	return out.String(), images
}

func isTextLikeContent(mimeType string, raw []byte) bool {
	mt := strings.ToLower(mimeType)
	if strings.HasPrefix(mt, "text/") || strings.Contains(mt, "json") || strings.Contains(mt, "xml") || strings.Contains(mt, "yaml") {
		return true
	}
	limit := len(raw)
	if limit > 8192 {
		limit = 8192
	}
	return !bytes.Contains(raw[:limit], []byte{0})
}

func truncateAtNewline(raw []byte, maxBytes int) []byte {
	if len(raw) <= maxBytes {
		return raw
	}
	cut := raw[:maxBytes]
	if idx := bytes.LastIndexByte(cut, '\n'); idx > maxBytes/2 {
		return cut[:idx]
	}
	return cut
}

func sanitizeUploadNameForPath(name string) string {
	out := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '.' || r == '-' || r == '_':
			return r
		case r >= 0x4e00 && r <= 0x9fff:
			return r
		default:
			return '_'
		}
	}, name)
	return strings.Trim(out, " .")
}
