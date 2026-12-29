package agent

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const maxSandboxDownloadBytes = 512 * 1024 * 1024

// ResolveFreeHandWorkspaceFile maps a container path under
// /fhdata/workspace/<sessionID> (or a relative path inside that default working
// directory) to a verified host file path. No container exec is required because
// the host workspace directory is bind-mounted into the sandbox container.
func (c *Coordinator) ResolveFreeHandWorkspaceFile(sessionID, rawPath string) (string, error) {
	m := c.peekFreeHand()
	if m == nil {
		var err error
		m, err = c.freeHand()
		if err != nil {
			return "", err
		}
	}
	return resolveSandboxWorkspacePath(m.workspaceDir(sessionID), sessionID, rawPath)
}

func resolveSandboxWorkspacePath(baseDir, sessionID, rawPath string) (string, error) {
	if !safeFreeHandID.MatchString(sessionID) {
		return "", errors.New("无效的会话 ID")
	}
	p := strings.TrimSpace(rawPath)
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		u, err := url.Parse(p)
		if err != nil {
			return "", errors.New("无效的 file:// 路径")
		}
		p = u.Path
	}
	p = strings.Trim(p, `"`)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", errors.New("路径为空或无效")
	}
	prefix := "/fhdata/workspace/" + sessionID
	var rel string
	switch {
	case p == prefix:
		return "", errors.New("该路径是目录而不是文件")
	case strings.HasPrefix(p, prefix+"/"):
		rel = strings.TrimPrefix(p, prefix+"/")
	case strings.HasPrefix(p, "/"):
		return "", errors.New("沙箱仅支持直接下载当前工作目录（" + prefix + "/）内的文件；其他路径请让 AI 先复制到工作目录")
	default:
		rel = p
	}
	rel = filepath.FromSlash(rel)
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || filepath.IsAbs(clean) {
		return "", errors.New("路径超出沙箱工作目录范围")
	}
	baseAbs, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(baseAbs, clean)
	relCheck, err := filepath.Rel(baseAbs, abs)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return "", errors.New("路径超出沙箱工作目录范围")
	}
	st, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", errors.New("沙箱工作目录中未找到该文件（可能已被清理或路径不在默认工作目录）")
		}
		return "", err
	}
	if st.IsDir() {
		return "", errors.New("该路径是目录，请选择具体文件下载")
	}
	if st.Size() > maxSandboxDownloadBytes {
		return "", errors.New("文件超过 512MB 下载上限")
	}
	// Resolve symlinks and ensure the real target stays inside the workspace.
	baseReal, bErr := filepath.EvalSymlinks(baseAbs)
	fileReal, fErr := filepath.EvalSymlinks(abs)
	if bErr == nil && fErr == nil {
		r, rErr := filepath.Rel(baseReal, fileReal)
		if rErr != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) {
			return "", errors.New("文件软链接指向工作目录之外，已拒绝下载")
		}
	}
	return abs, nil
}
