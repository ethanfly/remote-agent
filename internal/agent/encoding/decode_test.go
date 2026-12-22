package encoding

import (
	"bytes"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func TestDecodeBytesUTF8AndGBK(t *testing.T) {
	utf8Text := "你好，Remote Agent！"
	if got := DecodeBytes([]byte(utf8Text)); got != utf8Text {
		t.Fatalf("UTF-8 mismatch: got %q, want %q", got, utf8Text)
	}

	var buf bytes.Buffer
	w := transform.NewWriter(&buf, simplifiedchinese.GBK.NewEncoder())
	if _, err := w.Write([]byte("中文测试目录")); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()

	if got := DecodeBytes(buf.Bytes()); got != "中文测试目录" {
		t.Fatalf("GBK mismatch: got %q, want %q", got, "中文测试目录")
	}
}
