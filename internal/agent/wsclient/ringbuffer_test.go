package wsclient

import (
	"testing"

	"github.com/ethanfly/remote-agent/proto"
)

func TestRingBufferReplay(t *testing.T) {
	rb := NewRingBuffer(3)
	for i := int64(1); i <= 5; i++ {
		rb.Push(proto.ToolChunkPayload{CallID: "c1", Seq: i, Stream: "stdout", Data: "line"})
	}
	missed := rb.Since(2)
	if len(missed) != 3 || missed[0].Seq != 3 || missed[2].Seq != 5 {
		t.Fatalf("unexpected replay slice: %+v", missed)
	}
	if len(rb.Since(5)) != 0 {
		t.Fatalf("expected empty replay after latest seq")
	}
}
