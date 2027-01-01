package proto

const AgentInstall = "agents.install"
const AgentPreview = "agents.preview"
const AgentChat = "agents.chat"

const AgentHistory = "agents.history"
const AgentHistoryV2 = "agents.history.v2" // multi-drive scope and latest page

const AgentProbe = "agents.probe" // private, excluded from AllTools

// Supported local execution tools.
const (
	ToolProjectRead   = "fs.project_read"
	ToolProjectChange = "fs.project_change"
	ToolFSRead        = "fs.read"
	ToolFSWrite       = "fs.write"
	ToolFSWriteBase64 = "fs.write_base64"
	ToolFSEdit        = "fs.edit"
	ToolFSList        = "fs.list"
	ToolFSReadBase64  = "fs.read_base64"
	ToolFSMkdir       = "fs.mkdir"
	ToolFSRename      = "fs.rename"
	ToolFSRemove      = "fs.remove"
	ToolSearchGlob    = "search.glob"
	ToolSearchGrep    = "search.grep"
	ToolShellExec     = "shell.exec"
	ToolScreenCapture = "screen.capture"
	ToolInputControl  = "input.control"
)

// Platform-specific tools that executors only advertise when supported.
var platformTools = map[string][]string{
	ToolScreenCapture: {"windows", "linux"},
	ToolInputControl:  {"windows", "linux"},
}

// SupportsPlatform reports whether a tool can run on the given runtime.GOOS.
func SupportsPlatform(tool, goos string) bool {
	oses, ok := platformTools[tool]
	if !ok {
		return true
	}
	for _, o := range oses {
		if o == goos {
			return true
		}
	}
	return false
}

// ToolsForPlatform returns every tool the daemon on goos can execute.
func ToolsForPlatform(goos string) []string {
	all := AllTools()
	out := make([]string, 0, len(all))
	for _, t := range all {
		if SupportsPlatform(t, goos) {
			out = append(out, t)
		}
	}
	return out
}

func AllTools() []string {
	return []string{
		ToolProjectRead, ToolProjectChange,
		ToolFSRead,
		ToolFSWrite,
		ToolFSWriteBase64,
		ToolFSEdit,
		ToolFSList,
		ToolFSReadBase64,
		ToolFSMkdir,
		ToolFSRename,
		ToolFSRemove,
		ToolSearchGlob,
		ToolSearchGrep,
		ToolShellExec,
		ToolScreenCapture,
		ToolInputControl,
	}
}

func IsValidTool(name string) bool {
	for _, t := range AllTools() {
		if t == name {
			return true
		}
	}
	return false
}

// FSReadArgs reads a text file with 1-based line paging.
type FSReadArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type FSReadResult struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	TotalLines int    `json:"total_lines"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// FSWriteArgs writes or replaces an entire text file atomically.
type FSWriteArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type FSWriteResult struct {
	Path         string `json:"path"`
	BytesWritten int    `json:"bytes_written"`
	Created      bool   `json:"created"`
	Diff         string `json:"diff,omitempty"`
}

// FSWriteBase64Args writes arbitrary (including binary) bytes decoded from base64.
// Chunked uploads send the first chunk with Overwrite=true, Append=false and
// subsequent chunks with Append=true.
type FSWriteBase64Args struct {
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64"`
	Overwrite     bool   `json:"overwrite"`
	Append        bool   `json:"append,omitempty"`
}

// FSReadBase64Args reads a byte range of any (including binary) file as base64.
type FSReadBase64Args struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset,omitempty"`
	Length int    `json:"length,omitempty"` // requested bytes; default 768KB, max 2MB
}

type FSReadBase64Result struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`   // total file size in bytes
	Offset     int64  `json:"offset"` // starting byte offset of this chunk
	Bytes      int    `json:"bytes"`  // bytes in this chunk
	DataBase64 string `json:"data_base64"`
	EOF        bool   `json:"eof"`
}

type FSMkdirArgs struct {
	Path string `json:"path"`
}

type FSMkdirResult struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
}

type FSRenameArgs struct {
	Path    string `json:"path"`
	NewPath string `json:"new_path"` // absolute target path or bare new name in same directory
}

type FSRenameResult struct {
	Path    string `json:"path"`
	NewPath string `json:"new_path"`
}

type FSRemoveArgs struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

type FSRemoveResult struct {
	Path      string `json:"path"`
	Removed   bool   `json:"removed"`
	Recursive bool   `json:"recursive"`
}

// FSEditArgs performs exact text replacement while preserving line endings.
type FSEditArgs struct {
	Path       string `json:"path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

type FSEditResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
	Diff         string `json:"diff,omitempty"`
}

// FSListArgs lists directory entries up to MaxDepth.
type FSListArgs struct {
	Path     string `json:"path"`
	MaxDepth int    `json:"max_depth,omitempty"`
	All      bool   `json:"all,omitempty"`   // include .git / node_modules etc. (file manager)
	Limit    int    `json:"limit,omitempty"` // max entries (default 300, max 2000)
}

type FSEntry struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size,omitempty"`
	ModTime string `json:"mod_time,omitempty"`
}

type FSListResult struct {
	Root      string    `json:"root"`             // absolute path of the listed directory
	Parent    string    `json:"parent,omitempty"` // absolute parent path (empty when already at filesystem root)
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
}

// SearchGlobArgs matches file paths with glob patterns including **.
type SearchGlobArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

type SearchGlobResult struct {
	Root      string   `json:"root"`
	Matches   []string `json:"matches"`
	Truncated bool     `json:"truncated,omitempty"`
}

// SearchGrepArgs searches file contents with regex or literal text.
type SearchGrepArgs struct {
	Pattern       string `json:"pattern"`
	Path          string `json:"path,omitempty"`
	Glob          string `json:"glob,omitempty"`
	Literal       bool   `json:"literal,omitempty"`
	CaseSensitive *bool  `json:"case_sensitive,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

type GrepMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type SearchGrepResult struct {
	Root      string      `json:"root"`
	Engine    string      `json:"engine"` // "rg" | "builtin"
	Matches   []GrepMatch `json:"matches"`
	Truncated bool        `json:"truncated,omitempty"`
}

// ShellExecArgs executes a command in PowerShell (Windows) or sh/bash (Unix).
type ShellExecArgs struct {
	Command   string `json:"command"`
	Cwd       string `json:"cwd,omitempty"`
	TimeoutMS int    `json:"timeout_ms,omitempty"`
}

type ShellExecResult struct {
	Shell     string `json:"shell"`
	Cwd       string `json:"cwd"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exit_code"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ScreenCaptureArgs captures the current desktop (or one monitor) as a scaled JPEG.
type ScreenCaptureArgs struct {
	MaxWidth    int  `json:"max_width,omitempty"`    // output width cap in px; default 1600
	Quality     int  `json:"quality,omitempty"`      // JPEG quality 1-100; default 80
	AllMonitors bool `json:"all_monitors,omitempty"` // capture the whole virtual desktop instead of the primary monitor
	// MonitorIndex selects a monitor (1-based, 1 = primary monitor, 2..N other
	// monitors in enumeration order). 0 defaults to primary monitor; -1 captures
	// the entire virtual desktop (same as AllMonitors).
	MonitorIndex int `json:"monitor_index,omitempty"`
	// SkipUnchanged returns Unchanged=true without image bytes when the encoded
	// frame is identical to the previous capture with the same parameters.
	// Used by auto-refresh to avoid flicker, storage writes, and audit noise.
	SkipUnchanged bool `json:"skip_unchanged,omitempty"`
}

type ScreenCaptureResult struct {
	Width        int    `json:"width"`                 // native width in px of the captured region
	Height       int    `json:"height"`                // native height in px of the captured region
	OutWidth     int    `json:"out_width"`             // encoded image width
	OutHeight    int    `json:"out_height"`            // encoded image height
	Monitors     int    `json:"monitors"`              // total number of active monitors on the desktop
	MonitorIndex int    `json:"monitor_index"`         // 0 for primary/virtual, otherwise selected 1-based index
	OriginX      int    `json:"origin_x"`              // virtual-screen X offset of the captured region (for input mapping)
	OriginY      int    `json:"origin_y"`              // virtual-screen Y offset of the captured region (for input mapping)
	SHA256       string `json:"sha256,omitempty"`      // hex sha256 of the JPEG bytes
	Unchanged    bool   `json:"unchanged,omitempty"`   // true when SkipUnchanged matched previous frame (DataBase64 empty)
	MIME         string `json:"mime,omitempty"`        // always image/jpeg when data present
	Bytes        int    `json:"bytes"`                 // encoded JPEG size (0 when unchanged)
	DataBase64   string `json:"data_base64,omitempty"` // base64-encoded JPEG (empty when unchanged)
}

// InputControlArgs describes one mouse or keyboard action on the remote desktop.
type InputControlArgs struct {
	Action string  `json:"action"`           // "move" | "click" | "down" | "up" | "wheel" | "key" | "type" | "hotkey"
	X      float64 `json:"x,omitempty"`      // virtual-screen absolute X pixel (move/click)
	Y      float64 `json:"y,omitempty"`      // virtual-screen absolute Y pixel (move/click)
	Button string  `json:"button,omitempty"` // "left" | "right" | "middle" (default left)
	Delta  int     `json:"delta,omitempty"`  // wheel notches, positive = up/away, negative = down (wheel action)
	// Only direct pointer scrolling targets X/Y. Desktop Assistant and older
	// clients scroll at the current cursor, distinct from an explicit (0, 0).
	WheelAtPoint bool     `json:"wheel_at_point,omitempty"`
	Key          string   `json:"key,omitempty"`  // named key ("enter", "esc", "tab", ...) or single character (key action)
	Text         string   `json:"text,omitempty"` // unicode text to type (type action; max 2000 chars)
	Keys         []string `json:"keys,omitempty"` // chord keys e.g. ["ctrl","c"] (hotkey action)
}

type InputControlResult struct {
	Action string `json:"action"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}
