package wsclient

import (
	"sync"

	"github.com/ethanfly/remote-agent/proto"
)

// RingBuffer stores the most recent chunks of a running tool call so the server
// can replay missed output after a brief Wi-Fi drop or laptop wake.
type RingBuffer struct {
	mu     sync.Mutex
	maxLen int
	items  []proto.ToolChunkPayload
}

func NewRingBuffer(maxLen int) *RingBuffer {
	if maxLen <= 0 {
		maxLen = 256
	}
	return &RingBuffer{
		maxLen: maxLen,
		items:  make([]proto.ToolChunkPayload, 0, min(maxLen, 64)),
	}
}

func (r *RingBuffer) Push(c proto.ToolChunkPayload) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.items) == r.maxLen {
		copy(r.items, r.items[1:])
		r.items[len(r.items)-1] = c
		return
	}
	r.items = append(r.items, c)
}

func (r *RingBuffer) Since(lastSeq int64) []proto.ToolChunkPayload {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []proto.ToolChunkPayload
	for _, it := range r.items {
		if it.Seq > lastSeq {
			out = append(out, it)
		}
	}
	return out
}
