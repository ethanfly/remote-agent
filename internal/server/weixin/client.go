package weixin

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const origin = "https://ilinkai.weixin.qq.com"

var ErrExpired = errors.New("微信登录已失效，请重新扫码")
var errProtocol = errors.New("微信服务请求失败")

type Client struct{ HTTP *http.Client }
type Response struct {
	Ret      int       `json:"ret"`
	Code     int       `json:"errcode"`
	QR       string    `json:"qrcode"`
	Content  string    `json:"qrcode_img_content"`
	Status   string    `json:"status"`
	Bot      string    `json:"ilink_bot_id"`
	Token    string    `json:"bot_token"`
	Base     string    `json:"baseurl"`
	Redirect string    `json:"redirect_host"`
	Cursor   string    `json:"get_updates_buf"`
	Messages []Message `json:"msgs"`
}

func (c Client) call(ctx context.Context, path, token string, body map[string]any) (Response, error) {
	var out Response
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		body["base_info"] = map[string]string{"channel_version": "2.4.10"}
		data, _ = json.Marshal(body)
	}
	timeout := 15 * time.Second
	if path == "getupdates" || body == nil {
		timeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, origin+"/ilink/bot/"+path, bytes.NewReader(data))
	if err != nil {
		return out, errProtocol
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("iLink-App-Id", "bot")
	req.Header.Set("iLink-App-ClientVersion", "132106")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	var random [4]byte
	rand.Read(random[:])
	uin := strconv.FormatUint(uint64(binary.BigEndian.Uint32(random[:])), 10)
	req.Header.Set("X-WECHAT-UIN", base64.StdEncoding.EncodeToString([]byte(uin)))
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return out, errProtocol
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return out, ErrExpired
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || res.StatusCode != 200 || len(raw) > 4<<20 || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || json.Unmarshal(raw, &out) != nil {
		return Response{}, errProtocol
	}
	if out.Code == -14 || out.Ret == -14 {
		return Response{}, ErrExpired
	}
	if out.Code != 0 || out.Ret != 0 || (out.Base != "" && strings.TrimSuffix(out.Base, "/") != origin) || (out.Redirect != "" && out.Redirect != "ilinkai.weixin.qq.com") {
		return Response{}, errProtocol
	}
	return out, nil
}
func (c Client) Login(ctx context.Context) (Response, error) {
	out, err := c.call(ctx, "get_bot_qrcode?bot_type=3", "", map[string]any{"local_token_list": []string{}})
	if err == nil && (out.QR == "" || len(out.QR) > 2048 || out.Content == "" || len(out.Content) > 8192) {
		err = errProtocol
	}
	return out, err
}
func (c Client) Poll(ctx context.Context, qr, code string) (Response, error) {
	query := url.Values{"qrcode": {qr}}
	if code != "" {
		query.Set("verify_code", code)
	}
	return c.call(ctx, "get_qrcode_status?"+query.Encode(), "", nil)
}
func (c Client) Updates(ctx context.Context, token, cursor string) (Response, error) {
	return c.call(ctx, "getupdates", token, map[string]any{"get_updates_buf": cursor})
}
func (c Client) Send(ctx context.Context, token string, m Message) error {
	_, err := c.call(ctx, "sendmessage", token, map[string]any{"msg": m})
	return err
}
