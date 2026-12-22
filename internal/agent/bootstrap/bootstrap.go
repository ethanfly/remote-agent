// Package bootstrap reads and appends a self-contained pairing trailer at the
// end of a Windows PE binary (ignored by the OS loader) so users can download a
// pre-configured agentd installer directly from the web UI and double-click it.
package bootstrap

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
)

var Magic = [8]byte{'R', 'A', '_', 'P', 'A', 'I', 'R', '1'}

const trailerFixedSize = 4 + 8 // uint32 big-endian length + 8-byte Magic

// EmbeddedConfig is baked into the tail of a downloadable paired agentd.exe.
type EmbeddedConfig struct {
	ServerURL    string   `json:"server_url"`
	Code         string   `json:"code"`
	DeviceName   string   `json:"device_name,omitempty"`
	AllowedRoots []string `json:"allowed_roots,omitempty"`
}

// EncodeTrailer returns the raw bytes to append after a clean agentd binary.
func EncodeTrailer(cfg EmbeddedConfig) ([]byte, error) {
	payload, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if len(payload) > 64*1024 {
		return nil, errors.New("embedded pairing config too large")
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	out := make([]byte, 0, len(payload)+trailerFixedSize)
	out = append(out, payload...)
	out = append(out, lenBuf[:]...)
	out = append(out, Magic[:]...)
	return out, nil
}

// ReadFromFile inspects path for an EmbeddedConfig trailer. Returns (nil, 0, nil)
// when the binary is a clean unpaired executable. cleanSize is the exact byte
// length before the trailer so the installer can copy a clean agentd.exe.
func ReadFromFile(path string) (cfg *EmbeddedConfig, cleanSize int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if info.Size() < trailerFixedSize {
		return nil, info.Size(), nil
	}
	var fixed [trailerFixedSize]byte
	if _, err := f.ReadAt(fixed[:], info.Size()-trailerFixedSize); err != nil {
		return nil, 0, err
	}
	if !bytes.Equal(fixed[4:], Magic[:]) {
		return nil, info.Size(), nil
	}
	payloadLen := int64(binary.BigEndian.Uint32(fixed[:4]))
	if payloadLen <= 0 || payloadLen > 64*1024 || payloadLen+trailerFixedSize > info.Size() {
		return nil, info.Size(), nil
	}
	start := info.Size() - trailerFixedSize - payloadLen
	raw := make([]byte, payloadLen)
	if _, err := f.ReadAt(raw, start); err != nil {
		return nil, 0, err
	}
	var parsed EmbeddedConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, info.Size(), nil
	}
	return &parsed, start, nil
}

// CopyCleanExecutable copies the first cleanSize bytes of src to dst so the
// installed daemon no longer contains the one-time pairing trailer.
func CopyCleanExecutable(src, dst string, cleanSize int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, cleanSize)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}
