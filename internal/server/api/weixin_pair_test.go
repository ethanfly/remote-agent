package api

import (
	"testing"
	"time"
)

func TestWeixinPairLimits(t *testing.T) {
	c := wxChannel{code: "example", expires: time.Now().Add(-time.Second)}
	in := WeixinInput{Sender: "alice", Text: "example"}
	if c.acceptCode(in) != "" || c.pending != "" {
		t.Fatal("expired code accepted")
	}
	c.expires = time.Now().Add(time.Minute)
	for range 5 {
		c.acceptCode(WeixinInput{Sender: "bob", Text: "wrong"})
	}
	if c.acceptCode(in) != "" || c.pending != "" {
		t.Fatal("limit bypassed")
	}
	c.code, c.attempts = "example", 0
	if c.acceptCode(in) == "" || c.acceptCode(in) != "" || c.pending != "alice" {
		t.Fatal("code must be single use")
	}
}
