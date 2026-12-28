package localagents

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type InstallRequest struct {
	Device          string
	Provider        Provider
	Version, SHA256 string
}
type InstallReport struct{ Platform, Version, SHA256, Status string }
type release struct {
	Provider                  Provider
	Platform, Version, SHA256 string
}

var releaseNumber = regexp.MustCompile("^(0|[1-9][0-9]{0,5})[.](0|[1-9][0-9]{0,5})[.](0|[1-9][0-9]{0,5})$")
var digestPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var installing sync.Map

func (q InstallRequest) Valid(apply bool) bool {
	if _, err := Lookup(q.Provider); err != nil {
		return false
	}
	if apply {
		return releaseNumber.MatchString(q.Version) && digestPattern.MatchString(q.SHA256)
	}
	return q.Version == "" && q.SHA256 == ""
}
func rankVersion(v string) int64 {
	var rank int64
	for _, part := range strings.Split(v, ".") {
		n, _ := strconv.Atoi(part)
		rank = rank*1000000 + int64(n)
	}
	return rank
}
func packageDir(home string, id Provider) string {
	return filepath.Join(home, ".remote-agent", "packages", string(id))
}
func binaryName(id Provider) string {
	d, _ := Lookup(id)
	name := d.CLI
	if id == Valimart {
		name = "valimart"
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}
func smallFile(path string) []byte {
	if !trustedFile(path, false) {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return nil
	}
	return data
}
func signedRelease(dir string, id Provider) (release, bool) {
	key, err := hex.DecodeString(os.Getenv("REMOTE_AGENT_INSTALL_PUBLIC_KEY"))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return release{}, false
	}
	data := smallFile(filepath.Join(dir, "release.json"))
	sig := smallFile(filepath.Join(dir, "release.sig"))
	var r release
	if !ed25519.Verify(key, data, sig) || json.Unmarshal(data, &r) != nil {
		return release{}, false
	}
	return r, r.Provider == id && r.Platform == runtime.GOOS+"/"+runtime.GOARCH && releaseNumber.MatchString(r.Version) && digestPattern.MatchString(r.SHA256)
}

// A release becomes visible only after its entire staging directory is published.
func managedCLI(ctx context.Context, home string, id Provider) (string, string) {
	base := filepath.Join(packageDir(home, id), "installed")
	entries, _ := os.ReadDir(base)
	var path, best string
	for _, entry := range entries {
		v := entry.Name()
		if !entry.IsDir() || !releaseNumber.MatchString(v) || best != "" && rankVersion(v) <= rankVersion(best) {
			continue
		}
		candidate := filepath.Join(base, v, binaryName(id))
		r, valid := signedRelease(filepath.Dir(candidate), id)
		if valid && r.Version == v && trustedFile(candidate, true) && verifyPackage(ctx, candidate, r.SHA256, io.Discard) {
			path, best = candidate, v
		}
	}
	return path, best
}

type checkedReader struct {
	ctx    context.Context
	source io.Reader
}

func (r checkedReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(b)
}
func nativeExecutable(f *os.File) bool {
	var header [64]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return false
	}
	switch runtime.GOOS {
	case "windows":
		var pe [24]byte
		offset := int64(binary.LittleEndian.Uint32(header[60:]))
		if _, err := f.ReadAt(pe[:], offset); err != nil || string(header[:2]) != "MZ" || string(pe[:4]) != "PE\x00\x00" {
			return false
		}
		machine := binary.LittleEndian.Uint16(pe[4:])
		return runtime.GOARCH == "amd64" && machine == 0x8664 || runtime.GOARCH == "arm64" && machine == 0xaa64
	case "linux":
		if string(header[:4]) != "\x7fELF" || header[4] != 2 || header[5] != 1 {
			return false
		}
		machine := binary.LittleEndian.Uint16(header[18:])
		return runtime.GOARCH == "amd64" && machine == 62 || runtime.GOARCH == "arm64" && machine == 183
	}
	return false
}
func verifyPackage(ctx context.Context, path, digest string, out io.Writer) bool {
	if !trustedFile(path, false) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < 4 || info.Size() > 1<<30 {
		return false
	}
	if !nativeExecutable(f) {
		return false
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, out), checkedReader{ctx, io.LimitReader(f, info.Size()+1)})
	return err == nil && n == info.Size() && hex.EncodeToString(h.Sum(nil)) == digest
}
func Install(ctx context.Context, q InstallRequest, apply bool, allowed func() bool, emit func(string)) InstallReport {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return InstallReport{Status: "home"}
	}
	return install(ctx, home, q, apply, allowed, emit, version)
}
func install(parent context.Context, home string, q InstallRequest, apply bool, allowed func() bool, emit func(string), check func(context.Context, string) string) InstallReport {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	report := InstallReport{Platform: runtime.GOOS + "/" + runtime.GOARCH}
	stop := func(status string) InstallReport { report.Status = status; return report }
	if !q.Valid(apply) || !allowed() || ctx.Err() != nil {
		return stop("denied")
	}
	if _, loaded := installing.LoadOrStore(q.Provider, true); loaded {
		return stop("busy")
	}
	defer installing.Delete(q.Provider)
	base := packageDir(home, q.Provider)
	r, ok := signedRelease(base, q.Provider)
	if !ok {
		return stop("unconfigured")
	}
	report.Version, report.SHA256 = r.Version, r.SHA256
	if apply && (q.Version != r.Version || q.SHA256 != r.SHA256) {
		return stop("changed")
	}
	name := binaryName(q.Provider)
	source := filepath.Join(base, name)
	emit("verify")
	if !verifyPackage(ctx, source, r.SHA256, io.Discard) {
		return stop("integrity")
	}
	current, v := managedCLI(ctx, home, q.Provider)
	if current != "" && rankVersion(v) >= rankVersion(r.Version) {
		if v == r.Version && verifyPackage(ctx, current, r.SHA256, io.Discard) && check(ctx, current) == v {
			return stop("installed")
		}
		return stop("occupied")
	}
	if !apply {
		return stop("ready")
	}
	if !allowed() || ctx.Err() != nil {
		return stop("denied")
	}
	emit("stage")
	dir := filepath.Join(base, "installed")
	if os.MkdirAll(dir, 0700) != nil || !plainDir(dir) {
		return stop("storage")
	}
	tmp, err := os.MkdirTemp(dir, ".stage-")
	if err != nil {
		return stop("storage")
	}
	defer os.RemoveAll(tmp)
	target := filepath.Join(tmp, name)
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return stop("storage")
	}
	valid := verifyPackage(ctx, source, r.SHA256, f)
	if f.Close() != nil || !valid || !trustedFile(target, true) {
		return stop("integrity")
	}
	for _, file := range []string{"release.json", "release.sig"} {
		if os.WriteFile(filepath.Join(tmp, file), smallFile(filepath.Join(base, file)), 0600) != nil {
			return stop("storage")
		}
	}
	copied, valid := signedRelease(tmp, q.Provider)
	if !valid || copied != r {
		return stop("changed")
	}
	emit("recheck")
	if !allowed() || ctx.Err() != nil {
		return stop("denied")
	}
	if check(ctx, target) != r.Version {
		return stop("dependency")
	}
	latest, ok := signedRelease(base, q.Provider)
	if !ok || latest != r || !verifyPackage(ctx, target, r.SHA256, io.Discard) {
		return stop("changed")
	}
	if !allowed() || ctx.Err() != nil {
		return stop("denied")
	}
	destination := filepath.Join(dir, r.Version)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) || os.Rename(tmp, destination) != nil {
		return stop("occupied")
	}
	published := filepath.Join(destination, name)
	if !verifyPackage(ctx, published, r.SHA256, io.Discard) || !allowed() || check(ctx, published) != r.Version {
		// Retire only the release just published. Keep older installations visible.
		if os.Rename(destination, tmp) != nil {
			return stop("occupied")
		}
		return stop("dependency")
	}
	return stop("installed")
}
