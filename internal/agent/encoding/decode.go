// Package encoding decodes raw CLI output from Windows tools that may emit
// UTF-8 or legacy GBK/GB18030 bytes into clean UTF-8 strings.
package encoding

import (
	"bytes"
	"io"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// DecodeBytes returns valid UTF-8 text, falling back to GB18030/GBK decoding
// when invalid UTF-8 sequences are detected (common in older Windows CLIs).
func DecodeBytes(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(raw), simplifiedchinese.GB18030.NewDecoder()))
	if err == nil && utf8.Valid(decoded) {
		return string(decoded)
	}
	// Final fallback: replace invalid runes lossily.
	return string(bytes.ToValidUTF8(raw, []byte("\uFFFD")))
}
