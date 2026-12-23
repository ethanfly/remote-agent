package proto

// Supported local execution tools.
const (
	ToolFSRead        = "fs.read"
	ToolFSWrite       = "fs.write"
	ToolFSWriteBase64 = "fs.write_base64"
	ToolFSEdit        = "fs.edit"
	ToolFSList        = "fs.list"
	ToolSearchGlob    = "search.glob"
	ToolSearchGrep    = "search.grep"
	ToolShellExec     = "shell.exec"
	ToolScreenCapture = "screen.capture"
)

// Platform-specific tools that executors only advertise when supported.
var platformTools = map[string][]string{
	ToolScreenCapture: {"windows"},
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
		ToolFSRead,
		ToolFSWrite,
		ToolFSWriteBase64,
		ToolFSEdit,
		ToolFSList,
		ToolSearchGlob,
		ToolSearchGrep,
		ToolShellExec,
		ToolScreenCapture,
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
type FSWriteBase64Args struct {
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64"`
	Overwrite     bool   `json:"overwrite"`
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
}

type FSEntry struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size,omitempty"`
	ModTime string `json:"mod_time,omitempty"`
}

type FSListResult struct {
	Root      string    `json:"root"`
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

// SearchGrepArgs searches file contents using ripgrep or pure-Go fallback.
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

// ScreenCaptureArgs captures the current desktop as a scaled JPEG.
type ScreenCaptureArgs struct {
	MaxWidth    int  `json:"max_width,omitempty"`    // output width cap in px; default 1600
	Quality     int  `json:"quality,omitempty"`      // JPEG quality 1-100; default 80
	AllMonitors bool `json:"all_monitors,omitempty"` // capture the whole virtual desktop instead of the primary monitor
}

type ScreenCaptureResult struct {
	Width      int    `json:"width"`       // native screen width in px
	Height     int    `json:"height"`      // native screen height in px
	OutWidth   int    `json:"out_width"`   // encoded image width
	OutHeight  int    `json:"out_height"`  // encoded image height
	Monitors   int    `json:"monitors"`    // number of active monitors
	MIME       string `json:"mime"`        // always image/jpeg
	Bytes      int    `json:"bytes"`       // encoded JPEG size
	DataBase64 string `json:"data_base64"` // base64-encoded JPEG
}
