package weixin

import (
	"encoding/json"
	"testing"
)

func TestDirectTextAndReply(t *testing.T) {
	for _, id := range []string{`18446744073709551615`, `"18446744073709551615"`} {
		var m Message
		if err := json.Unmarshal([]byte(`{"message_id":`+id+`,"message_type":1,"message_state":2,"from_user_id":"u","to_user_id":"b","context_token":"ctx","item_list":[{"type":1,"text_item":{"text":" 你好 "}}]}`), &m); err != nil {
			t.Fatal(err)
		}
		if s, ok := m.DirectText("b"); !ok || s != "你好" || m.ID != "18446744073709551615" {
			t.Fatal("lost text or ID")
		}
		r, ok := m.Reply("b", "out", "收到")
		if !ok || r.To != "u" || r.ContextToken != "ctx" || r.Kind != 2 || r.Items[0].Text.Text != "收到" {
			t.Fatal("bad reply")
		}
		for _, change := range []func(*Message){func(x *Message) { x.To = "other" }, func(x *Message) { x.Group = "g" }, func(x *Message) { x.Kind = 2 }, func(x *Message) { x.State = 1 }, func(x *Message) { x.ID = "" }, func(x *Message) { x.Items = nil }} {
			bad := m
			change(&bad)
			if _, ok := bad.DirectText("b"); ok {
				t.Fatal("accepted unsafe envelope")
			}
		}
	}
}
