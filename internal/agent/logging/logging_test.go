package logging

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestSafeConsoleWriterDoesNotAbortMultiWriter(t *testing.T) {
	var buf bytes.Buffer
	failing := writerFunc(func(p []byte) (int, error) { return 0, errors.New("ERROR_INVALID_HANDLE") })
	mw := io.MultiWriter(SafeWriter(failing), &buf, SafeConsoleWriter())
	if _, err := mw.Write([]byte("hello log\n")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if buf.String() != "hello log\n" {
		t.Fatalf("file writer did not receive log bytes: %q", buf.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
