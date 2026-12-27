package store

import (
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
)

type Project struct {
	ID, Name, Root, Branch, Stack, Build, Test, Commands, Model, Rules, Skills, Memory, Env string
}

func projectJSON(p *Project) string { b, _ := json.Marshal(p); return string(b) }

type projectScanner struct{ target **Project }

func (s projectScanner) Scan(value any) error {
	switch v := value.(type) {
	case string:
		return json.Unmarshal([]byte(v), s.target)
	case []byte:
		return json.Unmarshal(v, s.target)
	}
	return errors.New("invalid project data")
}

var envNames = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(,[A-Za-z_][A-Za-z0-9_]*)*$`)
var drive = regexp.MustCompile(`^[A-Za-z]:/`)

func (p *Project) Valid(d *Device) bool {
	if p == nil {
		return true
	}
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 || len(projectJSON(p)) > 16384 || (p.Env != "" && !envNames.MatchString(p.Env)) {
		return false
	}
	for _, base := range d.AllowedRoots {
		if _, ok := projectPath(base, p.Root, d.OS == "windows", true); ok {
			return true
		}
	}
	return false
}

// Resolve paths for the remote OS, independent of the control server OS.
func projectPath(base, name string, win, absolute bool) (string, bool) {
	if !win && strings.Contains(name, "\\") {
		return "", false
	}
	base = strings.ReplaceAll(base, "\\", "/")
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.ContainsAny(name, "\x00\r\n") || strings.HasPrefix(name, "//") {
		return "", false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || win && part != "." && strings.TrimRight(part, ". ") != part {
			return "", false
		}
	}
	isAbs := strings.HasPrefix(name, "/")
	if win {
		isAbs = drive.MatchString(name)
		if strings.HasPrefix(name, "/") || strings.Contains(drive.ReplaceAllString(name, ""), ":") {
			return "", false
		}
	}
	if !isAbs {
		if absolute {
			return "", false
		}
		name = path.Join(base, name)
	}
	name = path.Clean(name)
	base = path.Clean(base)
	prefix, candidate := base, name
	if win {
		prefix = strings.ToLower(base)
		candidate = strings.ToLower(name)
	}
	if base != "*" && candidate != prefix && !strings.HasPrefix(candidate, strings.TrimSuffix(prefix, "/")+"/") {
		return "", false
	}
	if win && strings.HasSuffix(name, ":") {
		name += "/"
	}
	return name, true
}

func (p *Project) ToolArgs(d *Device, tool string, args json.RawMessage) (json.RawMessage, error) {
	if p == nil {
		return args, nil
	}
	invalid := errors.New("项目目录未授权或参数无效")
	if !p.Valid(d) {
		return nil, invalid
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil || fields == nil {
		return nil, invalid
	}
	for key := range fields {
		for _, reserved := range []string{"cwd", "path", "new_path"} {
			if key != reserved && strings.EqualFold(key, reserved) {
				return nil, invalid
			}
		}
	}
	if tool == "shell.exec" {
		fields["cwd"], _ = json.Marshal(p.Root)
	} else if strings.HasPrefix(tool, "fs.") || strings.HasPrefix(tool, "search.") {
		for _, key := range []string{"path", "new_path"} {
			raw, exists := fields[key]
			var name string
			if exists && json.Unmarshal(raw, &name) != nil {
				return nil, invalid
			}
			if key == "new_path" && !strings.ContainsAny(name, "/\\:") {
				if name == ".." {
					return nil, invalid
				}
				continue
			}
			if name == "" && tool != "fs.list" && !strings.HasPrefix(tool, "search.") {
				return nil, invalid
			}
			resolved, ok := projectPath(p.Root, name, d.OS == "windows", false)
			if !ok {
				return nil, invalid
			}
			fields[key], _ = json.Marshal(resolved)
		}
	}
	return json.Marshal(fields)
}
