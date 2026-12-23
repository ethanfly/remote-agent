// Package alert delivers device offline / recovery / update-failed / emergency-stop
// alerts via webhook (generic, WeCom, DingTalk, Feishu) and SMTP email, with
// cooldowns, persistence and SSE broadcasts.
package alert

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
)

const settingsKey = "alert_config"

type SMTPConfig struct {
	Enabled     bool     `json:"enabled"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Username    string   `json:"username"`
	PasswordEnc string   `json:"password_enc,omitempty"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	UseTLS      bool     `json:"use_tls"` // true = implicit TLS (port 465) or STARTTLS on other ports
}

type Config struct {
	Enabled              bool       `json:"enabled"`
	OfflineAfterSec      int        `json:"offline_after_sec"`
	NotifyOnOffline      bool       `json:"notify_on_offline"`
	NotifyOnRecovery     bool       `json:"notify_on_recovery"`
	NotifyOnUpdateFailed bool       `json:"notify_on_update_failed"`
	NotifyOnEstop        bool       `json:"notify_on_estop"`
	WebhookURL           string     `json:"webhook_url"`
	WebhookType          string     `json:"webhook_type"` // generic | wecom | dingtalk | feishu
	WebhookSecretEnc     string     `json:"webhook_secret_enc,omitempty"`
	SMTP                 SMTPConfig `json:"smtp"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:              false,
		OfflineAfterSec:      300,
		NotifyOnOffline:      true,
		NotifyOnRecovery:     false,
		NotifyOnUpdateFailed: true,
		NotifyOnEstop:        true,
		WebhookType:          "generic",
		SMTP: SMTPConfig{
			Port:   465,
			UseTLS: true,
		},
	}
}

// PublicView returns a JSON-safe view without encrypted secret blobs.
func (c Config) PublicView() map[string]any {
	smtpView := map[string]any{
		"enabled":      c.SMTP.Enabled,
		"host":         c.SMTP.Host,
		"port":         c.SMTP.Port,
		"username":     c.SMTP.Username,
		"from":         c.SMTP.From,
		"to":           c.SMTP.To,
		"use_tls":      c.SMTP.UseTLS,
		"has_password": c.SMTP.PasswordEnc != "",
	}
	if smtpView["to"] == nil {
		smtpView["to"] = []string{}
	}
	return map[string]any{
		"enabled":                 c.Enabled,
		"offline_after_sec":       c.OfflineAfterSec,
		"notify_on_offline":       c.NotifyOnOffline,
		"notify_on_recovery":      c.NotifyOnRecovery,
		"notify_on_update_failed": c.NotifyOnUpdateFailed,
		"notify_on_estop":         c.NotifyOnEstop,
		"webhook_url":             c.WebhookURL,
		"webhook_type":            c.WebhookType,
		"has_webhook_secret":      c.WebhookSecretEnc != "",
		"smtp":                    smtpView,
	}
}

// ConfigInput is the payload accepted from the admin settings API.
type ConfigInput struct {
	Enabled              *bool      `json:"enabled"`
	OfflineAfterSec      *int       `json:"offline_after_sec"`
	NotifyOnOffline      *bool      `json:"notify_on_offline"`
	NotifyOnRecovery     *bool      `json:"notify_on_recovery"`
	NotifyOnUpdateFailed *bool      `json:"notify_on_update_failed"`
	NotifyOnEstop        *bool      `json:"notify_on_estop"`
	WebhookURL           *string    `json:"webhook_url"`
	WebhookType          *string    `json:"webhook_type"`
	WebhookSecret        *string    `json:"webhook_secret"` // empty string clears; omit/null keeps existing
	SMTP                 *SMTPInput `json:"smtp"`
}

type SMTPInput struct {
	Enabled  *bool    `json:"enabled"`
	Host     *string  `json:"host"`
	Port     *int     `json:"port"`
	Username *string  `json:"username"`
	Password *string  `json:"password"` // empty string keeps existing; explicit "-" clears
	From     *string  `json:"from"`
	To       []string `json:"to"`
	UseTLS   *bool    `json:"use_tls"`
}

type Manager struct {
	store  *store.Store
	broker *sse.Broker
	cfg    *config.Config
	logger *slog.Logger
	httpC  *http.Client

	mu             sync.Mutex
	offlineSince   map[string]time.Time
	offlineAlerted map[string]bool
	lastSent       map[string]time.Time // cooldown key -> last sent
}

func New(st *store.Store, broker *sse.Broker, cfg *config.Config, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		store:          st,
		broker:         broker,
		cfg:            cfg,
		logger:         logger,
		httpC:          &http.Client{Timeout: 12 * time.Second},
		offlineSince:   make(map[string]time.Time),
		offlineAlerted: make(map[string]bool),
		lastSent:       make(map[string]time.Time),
	}
}

func (m *Manager) LoadConfig(ctx context.Context) Config {
	c := DefaultConfig()
	ok, err := m.store.GetSetting(ctx, settingsKey, &c)
	if err != nil || !ok {
		return c
	}
	c.normalize()
	return c
}

func (c *Config) normalize() {
	if c.OfflineAfterSec < 30 {
		c.OfflineAfterSec = 30
	}
	if c.OfflineAfterSec > 86400 {
		c.OfflineAfterSec = 86400
	}
	switch c.WebhookType {
	case "generic", "wecom", "dingtalk", "feishu":
	default:
		c.WebhookType = "generic"
	}
	if c.SMTP.Port <= 0 || c.SMTP.Port > 65535 {
		if c.SMTP.UseTLS {
			c.SMTP.Port = 465
		} else {
			c.SMTP.Port = 587
		}
	}
	if c.SMTP.To == nil {
		c.SMTP.To = []string{}
	}
}

func (m *Manager) SaveConfig(ctx context.Context, in ConfigInput) (Config, error) {
	cur := m.LoadConfig(ctx)
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.OfflineAfterSec != nil {
		cur.OfflineAfterSec = *in.OfflineAfterSec
	}
	if in.NotifyOnOffline != nil {
		cur.NotifyOnOffline = *in.NotifyOnOffline
	}
	if in.NotifyOnRecovery != nil {
		cur.NotifyOnRecovery = *in.NotifyOnRecovery
	}
	if in.NotifyOnUpdateFailed != nil {
		cur.NotifyOnUpdateFailed = *in.NotifyOnUpdateFailed
	}
	if in.NotifyOnEstop != nil {
		cur.NotifyOnEstop = *in.NotifyOnEstop
	}
	if in.WebhookURL != nil {
		u := strings.TrimSpace(*in.WebhookURL)
		if u != "" {
			pu, err := url.Parse(u)
			if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
				return cur, errors.New("webhook_url 必须是有效的 http(s) 地址")
			}
		}
		cur.WebhookURL = u
	}
	if in.WebhookType != nil {
		cur.WebhookType = *in.WebhookType
	}
	if in.WebhookSecret != nil {
		if *in.WebhookSecret == "-" {
			cur.WebhookSecretEnc = ""
		} else if *in.WebhookSecret != "" {
			enc, err := auth.EncryptSecret(m.cfg.SecretKey, *in.WebhookSecret)
			if err != nil {
				return cur, err
			}
			cur.WebhookSecretEnc = enc
		}
	}
	if in.SMTP != nil {
		s := in.SMTP
		if s.Enabled != nil {
			cur.SMTP.Enabled = *s.Enabled
		}
		if s.Host != nil {
			cur.SMTP.Host = strings.TrimSpace(*s.Host)
		}
		if s.Port != nil {
			cur.SMTP.Port = *s.Port
		}
		if s.Username != nil {
			cur.SMTP.Username = strings.TrimSpace(*s.Username)
		}
		if s.Password != nil {
			if *s.Password == "-" {
				cur.SMTP.PasswordEnc = ""
			} else if *s.Password != "" {
				enc, err := auth.EncryptSecret(m.cfg.SecretKey, *s.Password)
				if err != nil {
					return cur, err
				}
				cur.SMTP.PasswordEnc = enc
			}
			// empty string keeps existing password
		}
		if s.From != nil {
			cur.SMTP.From = strings.TrimSpace(*s.From)
		}
		if s.To != nil {
			to := make([]string, 0, len(s.To))
			for _, a := range s.To {
				a = strings.TrimSpace(a)
				if a != "" {
					to = append(to, a)
				}
			}
			cur.SMTP.To = to
		}
		if s.UseTLS != nil {
			cur.SMTP.UseTLS = *s.UseTLS
		}
	}
	cur.normalize()
	if err := m.store.SetSetting(ctx, settingsKey, cur); err != nil {
		return cur, err
	}
	return cur, nil
}

type Message struct {
	Kind       string `json:"kind"` // offline | recovery | update_failed | estop | test
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Time       string `json:"time"`
}

// BuildWebhook builds the HTTP URL (with signature query for DingTalk) and JSON body.
func BuildWebhook(webhookType, rawURL, secret string, msg Message, now time.Time) (string, []byte, error) {
	text := fmt.Sprintf("【%s】%s\n%s\n设备：%s (%s)\n时间：%s",
		strings.ToUpper(msg.Severity), msg.Title, msg.Body, msg.DeviceName, msg.DeviceID, msg.Time)

	switch webhookType {
	case "wecom":
		b, err := json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]any{"content": text},
		})
		return rawURL, b, err
	case "dingtalk":
		target := rawURL
		var body map[string]any
		if secret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			stringToSign := ts + "\n" + secret
			h := hmac.New(sha256.New, []byte(secret))
			h.Write([]byte(stringToSign))
			sign := url.QueryEscape(base64.StdEncoding.EncodeToString(h.Sum(nil)))
			sep := "?"
			if strings.Contains(target, "?") {
				sep = "&"
			}
			target = target + sep + "timestamp=" + ts + "&sign=" + sign
		}
		body = map[string]any{
			"msgtype": "text",
			"text":    map[string]any{"content": text},
			"at":      map[string]any{"isAtAll": false},
		}
		b, err := json.Marshal(body)
		return target, b, err
	case "feishu":
		body := map[string]any{
			"msg_type": "text",
			"content":  map[string]any{"text": text},
		}
		if secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			stringToSign := ts + "\n" + secret
			h := hmac.New(sha256.New, []byte(stringToSign))
			h.Write([]byte{})
			body["timestamp"] = ts
			body["sign"] = base64.StdEncoding.EncodeToString(h.Sum(nil))
		}
		b, err := json.Marshal(body)
		return rawURL, b, err
	default: // generic
		b, err := json.Marshal(map[string]any{
			"type":        msg.Kind,
			"severity":    msg.Severity,
			"title":       msg.Title,
			"message":     msg.Body,
			"text":        text,
			"device_id":   msg.DeviceID,
			"device_name": msg.DeviceName,
			"time":        msg.Time,
		})
		return rawURL, b, err
	}
}

func (m *Manager) postWebhook(ctx context.Context, cfg Config, msg Message) error {
	secret := ""
	if cfg.WebhookSecretEnc != "" {
		if s, err := auth.DecryptSecret(m.cfg.SecretKey, cfg.WebhookSecretEnc); err == nil {
			secret = s
		}
	}
	target, body, err := BuildWebhook(cfg.WebhookType, cfg.WebhookURL, secret, msg, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := m.httpC.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// WeCom/DingTalk/Feishu return 200 with errcode != 0 on token/signature errors.
		var probe struct {
			ErrCode *int   `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
			Code    *int   `json:"code"`
			Msg     string `json:"msg"`
		}
		if json.Unmarshal(rb, &probe) == nil {
			if probe.ErrCode != nil && *probe.ErrCode != 0 {
				return fmt.Errorf("webhook rejected: errcode=%d errmsg=%s", *probe.ErrCode, probe.ErrMsg)
			}
			if probe.Code != nil && *probe.Code != 0 {
				return fmt.Errorf("webhook rejected: code=%d msg=%s", *probe.Code, probe.Msg)
			}
		}
		return nil
	}
	return fmt.Errorf("webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb))[:minInt(200, len(strings.TrimSpace(string(rb))))])
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// BuildEmail returns RFC 5322 message bytes with UTF-8 headers.
func BuildEmail(from string, to []string, msg Message) []byte {
	subject := fmt.Sprintf("【Remote Agent 告警】%s", msg.Title)
	// RFC 2047 base64 encoded-word for non-ASCII subjects.
	encSubject := "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?="
	lines := []string{
		"From: " + from,
		"To: " + strings.Join(to, ", "),
		"Subject: " + encSubject,
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: 8bit",
		"MIME-Version: 1.0",
		"",
		msg.Body,
		"",
		fmt.Sprintf("类型：%s\n级别：%s\n设备：%s (%s)\n时间：%s\n", msg.Kind, msg.Severity, msg.DeviceName, msg.DeviceID, msg.Time),
	}
	return []byte(strings.Join(lines, "\r\n"))
}

func (m *Manager) sendSMTP(ctx context.Context, sc SMTPConfig, msg Message) error {
	if strings.TrimSpace(sc.Host) == "" || len(sc.To) == 0 {
		return errors.New("SMTP host or recipients not configured")
	}
	pass := ""
	if sc.PasswordEnc != "" {
		p, err := auth.DecryptSecret(m.cfg.SecretKey, sc.PasswordEnc)
		if err != nil {
			return fmt.Errorf("decrypt SMTP password: %w", err)
		}
		pass = p
	}
	from := sc.From
	if from == "" {
		from = sc.Username
	}
	if from == "" {
		return errors.New("SMTP from address is required")
	}
	payload := BuildEmail(from, sc.To, msg)
	addr := fmt.Sprintf("%s:%d", sc.Host, sc.Port)

	var authMechanism smtp.Auth
	if sc.Username != "" {
		authMechanism = smtp.PlainAuth("", sc.Username, pass, sc.Host)
	}

	if sc.Port == 465 {
		// Implicit TLS (SMTPS)
		d := &tls.Dialer{Config: &tls.Config{ServerName: sc.Host, MinVersion: tls.VersionTLS12}}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("SMTP TLS dial: %w", err)
		}
		c, err := smtp.NewClient(conn, sc.Host)
		if err != nil {
			_ = conn.Close()
			return err
		}
		defer c.Close()
		return smtpSendWithClient(c, from, sc.To, payload, authMechanism)
	}

	if sc.UseTLS {
		// Explicit STARTTLS on submission ports (587 etc.)
		c, err := smtpDialContext(ctx, addr)
		if err != nil {
			return err
		}
		defer c.Close()
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: sc.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("SMTP STARTTLS: %w", err)
			}
		}
		return smtpSendWithClient(c, from, sc.To, payload, authMechanism)
	}
	return smtp.SendMail(addr, authMechanism, from, sc.To, payload)
}

func smtpDialContext(ctx context.Context, addr string) (*smtp.Client, error) {
	d := &netDialerShim{}
	conn, err := d.dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	host, _, _ := splitHostPort(addr)
	return smtp.NewClient(conn, host)
}

func smtpSendWithClient(c *smtp.Client, from string, to []string, payload []byte, a smtp.Auth) error {
	if a != nil {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(a); err != nil {
				return fmt.Errorf("SMTP auth failed: %w", err)
			}
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, r := range to {
		if err := c.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// SendTest synchronously sends a test alert over the requested channel(s).
func (m *Manager) SendTest(ctx context.Context, channel string) map[string]string {
	cfg := m.LoadConfig(ctx)
	results := map[string]string{}
	msg := Message{
		Kind:       "test",
		Severity:   "info",
		Title:      "告警通道测试成功",
		Body:       "这是一条来自 Remote Agent 的测试告警，用于验证 Webhook / 邮件通知配置是否正确。",
		DeviceID:   "server",
		DeviceName: "Remote Agent Server",
		Time:       time.Now().Format(time.RFC3339),
	}
	sendWebhook := channel == "webhook" || channel == "all" || channel == ""
	sendSMTPFlag := channel == "smtp" || channel == "all"

	if sendWebhook {
		if strings.TrimSpace(cfg.WebhookURL) == "" {
			if channel == "webhook" {
				results["webhook"] = "未填写 Webhook URL"
			}
		} else {
			wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := m.postWebhook(wctx, cfg, msg)
			cancel()
			if err != nil {
				results["webhook"] = "失败: " + err.Error()
			} else {
				results["webhook"] = "ok"
			}
		}
	}
	if sendSMTPFlag {
		if strings.TrimSpace(cfg.SMTP.Host) == "" || len(cfg.SMTP.To) == 0 {
			if channel == "smtp" {
				results["smtp"] = "未填写 SMTP 服务器或收件人"
			}
		} else {
			sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := m.sendSMTP(sctx, cfg.SMTP, msg)
			cancel()
			if err != nil {
				results["smtp"] = "失败: " + err.Error()
			} else {
				results["smtp"] = "ok"
			}
		}
	}
	if len(results) == 0 {
		results["info"] = "请先在上方配置 Webhook URL 或启用 SMTP 邮件"
	}
	ev := &store.AlertEvent{
		ID:             "al_" + hex.EncodeToString([]byte(strconv.FormatInt(time.Now().UnixNano(), 36))),
		Kind:           "test",
		DeviceID:       "server",
		DeviceName:     "Remote Agent Server",
		Severity:       "info",
		Title:          msg.Title,
		Message:        msg.Body,
		ChannelResults: results,
		CreatedAt:      time.Now().UnixMilli(),
	}
	m.record(ctx, ev)
	return results
}

// Notify sends an alert (respecting global enabled + per-kind switch + cooldown).
func (m *Manager) Notify(deviceID, deviceName, kind, severity, title, body string) {
	cfg := m.LoadConfig(context.Background())
	if !cfg.Enabled {
		return
	}
	switch kind {
	case "offline":
		if !cfg.NotifyOnOffline {
			return
		}
	case "recovery":
		if !cfg.NotifyOnRecovery {
			return
		}
	case "update_failed":
		if !cfg.NotifyOnUpdateFailed {
			return
		}
	case "estop":
		if !cfg.NotifyOnEstop {
			return
		}
	}

	cooldownKey := kind + "|" + deviceID
	m.mu.Lock()
	if last, ok := m.lastSent[cooldownKey]; ok && time.Since(last) < 10*time.Minute {
		m.mu.Unlock()
		m.logger.Info("alert suppressed by 10-minute cooldown", "kind", kind, "device_id", deviceID)
		return
	}
	m.lastSent[cooldownKey] = time.Now()
	m.mu.Unlock()

	msg := Message{
		Kind: kind, Severity: severity, Title: title, Body: body,
		DeviceID: deviceID, DeviceName: deviceName,
		Time: time.Now().Format(time.RFC3339),
	}
	results := map[string]string{}
	sentAny := false
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if cfg.WebhookURL != "" {
		if err := m.postWebhook(ctx, cfg, msg); err != nil {
			results["webhook"] = "失败: " + err.Error()
		} else {
			results["webhook"] = "ok"
			sentAny = true
		}
	}
	if cfg.SMTP.Enabled && cfg.SMTP.Host != "" && len(cfg.SMTP.To) > 0 {
		if err := m.sendSMTP(ctx, cfg.SMTP, msg); err != nil {
			results["smtp"] = "失败: " + err.Error()
		} else {
			results["smtp"] = "ok"
			sentAny = true
		}
	}
	if !sentAny && len(results) == 0 {
		results["local"] = "已记录站内告警（未配置外部 Webhook/SMTP 渠道）"
	}

	ev := &store.AlertEvent{
		ID:             "al_" + hex.EncodeToString([]byte(strconv.FormatInt(time.Now().UnixNano(), 36))),
		Kind:           kind,
		DeviceID:       deviceID,
		DeviceName:     deviceName,
		Severity:       severity,
		Title:          title,
		Message:        body,
		ChannelResults: results,
		CreatedAt:      time.Now().UnixMilli(),
	}
	m.record(context.Background(), ev)
}

func (m *Manager) record(ctx context.Context, ev *store.AlertEvent) {
	if err := m.store.InsertAlertEvent(ctx, ev); err != nil {
		m.logger.Warn("failed to persist alert event", "err", err)
	}
	if m.broker != nil {
		m.broker.BroadcastUsers("alert_event", ev)
	}
}

// HandleStatusChange is called by the server on Hub online/offline transitions.
// Offline alerts only start counting after a confirmed offline (post 15s grace),
// and fire once offline_after_sec has elapsed. Recovery optionally fires on return.
func (m *Manager) HandleStatusChange(deviceID, deviceName, status string) {
	if deviceID == "" {
		return
	}
	now := time.Now()
	m.mu.Lock()
	switch status {
	case "offline":
		if _, exists := m.offlineSince[deviceID]; !exists {
			m.offlineSince[deviceID] = now
		}
		m.mu.Unlock()
	case "online":
		wasAlerted := m.offlineAlerted[deviceID]
		delete(m.offlineSince, deviceID)
		delete(m.offlineAlerted, deviceID)
		m.mu.Unlock()
		if wasAlerted {
			if deviceName == "" {
				if d, err := m.store.GetDeviceByID(context.Background(), deviceID); err == nil && d != nil {
					deviceName = d.Name
				} else {
					deviceName = deviceID
				}
			}
			go m.Notify(deviceID, deviceName, "recovery", "info", "设备已恢复在线", fmt.Sprintf("设备 %s 在离线后重新上线连接。", deviceName))
		}
	default:
		m.mu.Unlock()
	}
}

// Run starts the background offline-threshold evaluator. Safe to run as a single goroutine.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.evaluateOffline(ctx)
		}
	}
}

func (m *Manager) evaluateOffline(ctx context.Context) {
	cfg := m.LoadConfig(ctx)
	threshold := time.Duration(cfg.OfflineAfterSec) * time.Second
	type dueItem struct {
		id string
		d  time.Duration
	}
	var due []dueItem
	now := time.Now()

	m.mu.Lock()
	for id, since := range m.offlineSince {
		if m.offlineAlerted[id] {
			continue
		}
		if now.Sub(since) >= threshold {
			m.offlineAlerted[id] = true
			due = append(due, dueItem{id: id, d: now.Sub(since).Round(time.Second)})
		}
	}
	m.mu.Unlock()

	for _, item := range due {
		name := item.id
		if d, err := m.store.GetDeviceByID(ctx, item.id); err == nil && d != nil {
			name = d.Name
		}
		m.Notify(item.id, name, "offline", "critical",
			"设备持续离线超过阈值",
			fmt.Sprintf("设备 %s 已离线约 %s（超过设定的 %d 秒阈值），请检查网络、电源或本机守护进程状态。",
				name, formatDurationCN(item.d), cfg.OfflineAfterSec))
	}
}

func formatDurationCN(d time.Duration) string {
	mins := int(d.Minutes())
	if mins < 1 {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	if mins < 60 {
		return fmt.Sprintf("%d 分钟", mins)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", mins/60, mins%60)
}
