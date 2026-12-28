package executor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
)

type gitView struct{ Text, Version string }
type gitBuffer struct{ data bytes.Buffer }

func (b *gitBuffer) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > 192<<10 {
		return 0, errors.New("Git 输出过大")
	}
	return b.data.Write(p)
}

var gitName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_./-]{0,99}$")
var gitSecret = regexp.MustCompile("(?i)(https?://[^ /]+@|bearer +|pass[w]ord|secret|token|api[_-]?key|private key|gh[pousr]_|github_pat_|sk-[a-z0-9]{10})[^\\r\\n]*")
var gitKey = regexp.MustCompile("^(core[.](repositoryformatversion|filemode|bare|logallrefupdates|symlinks|ignorecase|autocrlf|longpaths|precomposeunicode)|user[.](name|email)|remote[.][^.]+[.](url|fetch)|branch[.].+[.](remote|merge|vscode-merge-base)|extensions[.]objectformat)$")

func projectGit(parent context.Context, root string, change bool, action, name, message, version string) (gitView, error) {
	var v gitView
	denied := guard.ErrPathDenied
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if strings.HasPrefix(filepath.ToSlash(root), "//") || len(message) > 2048 || len(name) > 100 || len(version) > 64 {
		return v, denied
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false"}, args...)...)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C"}
		cmd.Env = append(cmd.Env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(root))
		var out gitBuffer
		cmd.Stdout = &out
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			return "", errors.New("Git 操作失败，请检查 Git、分支、暂存区、本地作者配置或输出大小（192 KiB）")
		}
		return out.data.String(), nil
	}
	check := func(dir string) error {
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return errors.New("需要独立 Git 仓库")
		}
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || (!d.IsDir() && !d.Type().IsRegular()) {
				return denied
			}
			rel, _ := filepath.Rel(dir, path)
			rel = strings.ToLower(filepath.ToSlash(rel))
			if rel == "commondir" || strings.HasSuffix(rel, "alternates") || strings.HasPrefix(rel, "hooks/") && !strings.HasSuffix(rel, ".sample") {
				return errors.New("不支持外部对象库或自定义钩子")
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, required := range []string{"HEAD", "config", "objects", "refs"} {
			if _, err := os.Lstat(filepath.Join(dir, required)); err != nil {
				return denied
			}
		}
		keys, err := run("config", "--file", filepath.Join(dir, "config"), "--no-includes", "--name-only", "--list", "-z")
		if err != nil {
			return err
		}
		for _, key := range strings.Split(strings.TrimSuffix(keys, "\x00"), "\x00") {
			if !gitKey.MatchString(key) {
				return errors.New("仓库包含未授权的 Git 配置")
			}
		}
		return nil
	}
	if err := check(filepath.Join(root, ".git")); err != nil {
		return v, err
	}
	show := func(args ...string) (gitView, error) {
		out, err := run(args...)
		return gitView{Text: gitSecret.ReplaceAllString(out, "[已脱敏]")}, err
	}
	diff := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=all", "--no-renames"}
	if !change {
		switch action {
		case "git.status":
			return show("status", "--short", "--branch", "--ignore-submodules=all")
		case "git.branches":
			return show("branch", "--list", "--no-color")
		case "git.history":
			return show("log", "-40", "--format=%h %as %s")
		case "git.worktrees":
			return show("worktree", "list", "--porcelain")
		case "git.diff", "git.conflicts", "git.staged":
			if action == "git.staged" {
				diff = append(diff, "--cached")
			} else if action == "git.conflicts" {
				diff = append(diff, "--cc", "--diff-filter=U")
			}
			paths, err := run(append(diff, "--name-only", "-z")...)
			if err != nil {
				return v, err
			}
			for _, p := range strings.Split(paths, "\x00") {
				if guard.IsSensitivePath(p) {
					return v, denied
				}
			}
			return show(diff...)
		case "git.previewCommit", "git.previewPush":
		default:
			return v, denied
		}
	}
	if action == "git.previewCommit" || action == "git.previewPush" || action == "git.commit" || action == "git.push" {
		branch, err := run("symbolic-ref", "--short", "HEAD")
		branch = strings.TrimSpace(branch)
		if err != nil || !gitName.MatchString(branch) {
			return v, denied
		}
		state, err := run("status", "--porcelain=v2", "--branch", "--untracked-files=no", "--ignore-submodules=all")
		if err != nil {
			return v, err
		}
		var args []string
		if action == "git.push" || action == "git.previewPush" {
			remote, err := run("config", "--local", "--get", "remote.origin.url")
			remote = filepath.FromSlash(strings.TrimSpace(remote))
			rel, relErr := filepath.Rel(root, remote)
			if err != nil || relErr != nil || !filepath.IsLocal(rel) || rel == "." || !filepath.IsAbs(remote) || filepath.Clean(remote) != remote || strings.Contains("/"+strings.ToLower(filepath.ToSlash(rel))+"/", "/.git/") || guard.IsSensitivePath(remote) {
				return v, errors.New("origin 必须为项目内本地裸仓库绝对路径")
			}
			real, err := filepath.EvalSymlinks(remote)
			if err != nil || real != remote || check(remote) != nil {
				return v, denied
			}
			bare, err := run("--git-dir="+remote, "rev-parse", "--is-bare-repository")
			if err != nil || strings.TrimSpace(bare) != "true" {
				return v, denied
			}
			head, err := run("rev-parse", "--verify", "HEAD")
			if err != nil {
				return v, err
			}
			previous, err := run("--git-dir="+remote, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
			if err != nil {
				return v, err
			}
			if previous == head {
				return v, errors.New("目标分支已同步")
			}
			if previous == "" {
				previous = "新分支"
			}
			v.Text = "推送 " + strings.TrimSpace(head) + " → " + remote + " / " + branch + "\n目标当前版本：" + strings.TrimSpace(previous)
			args = []string{"push", "--no-follow-tags", "--", remote, strings.TrimSpace(head) + ":refs/heads/" + branch}
		} else {
			if strings.TrimSpace(message) == "" || gitSecret.MatchString(message) {
				return v, errors.New("请填写无敏感信息的提交说明")
			}
			files, err := run("diff", "--cached", "--name-only", "--no-renames", "-z")
			if err != nil || files == "" {
				return v, errors.New("请先在本机暂存修改")
			}
			for _, p := range strings.Split(files, "\x00") {
				if guard.IsSensitivePath(p) {
					return v, denied
				}
			}
			index, err := run("diff", "--cached", "--raw", "--no-abbrev", "--no-renames", "-z")
			if err != nil {
				return v, err
			}
			state += index
			v.Text = "提交到 " + branch + "\n" + message + "\n" + strings.ReplaceAll(files, "\x00", "\n")
			args = []string{"commit", "-m", message}
		}
		v.Version = digest([]byte(root + "\x00" + state + "\x00" + v.Text))
		v.Text = gitSecret.ReplaceAllString(v.Text, "[已脱敏]")
		if !change {
			return v, nil
		}
		if version != v.Version {
			return gitView{}, errors.New("缺少确认或状态已变化，请重新预览")
		}
		return show(args...)
	}
	if !change || !gitName.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "//") || name == "HEAD" {
		return v, denied
	}
	switch action {
	case "git.create":
		return show("branch", "--", name)
	case "git.switch":
		return show("switch", "--no-guess", "--no-overwrite-ignore", "--", name)
	case "git.addTree", "git.removeTree":
		if strings.Contains(name, "/") || strings.HasSuffix(name, ".") {
			return v, denied
		}
		path := filepath.Join(root, "ra-wt-"+name)
		if action == "git.addTree" {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return v, denied
			}
			return show("worktree", "add", "--detach", "--", path, "HEAD")
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path {
			return v, denied
		}
		entries, err := run("worktree", "list", "--porcelain", "-z")
		if err != nil || !strings.Contains("\x00"+entries, "\x00worktree "+filepath.ToSlash(path)+"\x00") {
			return v, denied
		}
		link := filepath.Join(path, ".git")
		st, err := os.Lstat(link)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
			return v, denied
		}
		data, err := os.ReadFile(link)
		if err != nil || strings.TrimSpace(string(data)) != "gitdir: "+filepath.ToSlash(filepath.Join(root, ".git", "worktrees", filepath.Base(path))) {
			return v, denied
		}
		dirty, err := run("-C", path, "status", "--porcelain", "--ignored")
		if err != nil || dirty != "" {
			return v, errors.New("工作树非空或有修改")
		}
		return show("worktree", "remove", "--", path)
	}
	return v, denied
}
