// Package weixin contains the device-independent iLink message boundary.
package weixin

import (
	"encoding/json"
	"strconv"
	"strings"
)

// MessageID preserves uint64 wire IDs, including when sent as JSON strings.
type MessageID string

func (m *MessageID) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		*m = ""
		return nil
	} // ignore an invalid item, not the whole cursor page
	*m = MessageID(strconv.FormatUint(n, 10))
	return nil
}

type TextItem struct {
	Text string `json:"text"`
}
type Item struct {
	Type int       `json:"type"`
	Text *TextItem `json:"text_item,omitempty"`
}
type Message struct {
	ID           MessageID `json:"message_id,omitempty"`
	From         string    `json:"from_user_id"`
	To           string    `json:"to_user_id"`
	Group        string    `json:"group_id,omitempty"`
	Kind         int       `json:"message_type"`
	State        int       `json:"message_state"`
	Items        []Item    `json:"item_list"`
	ContextToken string    `json:"context_token"`
	ClientID     string    `json:"client_id,omitempty"`
}

// DirectText only filters the envelope. Verify the sender binding and claim
// (bot,sender,id) durably before dispatch. Never execute quoted text.
func (m Message) DirectText(bot string) (string, bool) {
	if bot == "" || m.To != bot || m.From == "" || m.From == bot || m.Group != "" || m.Kind != 1 || m.State != 2 || m.ID == "" || m.ID == "0" || m.ContextToken == "" || len(m.Items) != 1 {
		return "", false
	}
	it := m.Items[0]
	if it.Type != 1 || it.Text == nil {
		return "", false
	}
	s := strings.TrimSpace(it.Text.Text)
	if s == "" || len(s) > 32768 {
		return "", false
	}
	return s, true
}

func (m Message) Reply(bot, clientID, text string) (Message, bool) {
	if _, ok := m.DirectText(bot); !ok || clientID == "" || strings.TrimSpace(text) == "" {
		return Message{}, false
	}
	return Message{To: m.From, ClientID: clientID, ContextToken: m.ContextToken, Kind: 2, State: 2, Items: []Item{{Type: 1, Text: &TextItem{Text: text}}}}, true
}
