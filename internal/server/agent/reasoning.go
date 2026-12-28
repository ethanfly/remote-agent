package agent

import (
	"net/url"
	"strings"
)

func ValidEffort(v string) bool {
	switch v {
	case "auto", "default", "minimal", "low", "medium", "high", "xhigh", "max", "none":
		return true
	}
	return false
}

func modelSlug(model string) string {
	return strings.ToLower(model[strings.LastIndex(model, "/")+1:])
}

func completionTokens(model string) bool {
	s := modelSlug(model)
	for _, prefix := range []string{"o1", "o3", "o4", "gpt-5", "gpt-6"} {
		if s == prefix || strings.HasPrefix(s, prefix+"-") || strings.HasPrefix(s, prefix+".") {
			return true
		}
	}
	return false
}

// A catalog's explicit recommendation wins. Unknown models keep their own defaults.
func AutoEffort(model, hint string) string {
	if hint == "default" {
		return ""
	}
	if ValidEffort(hint) && hint != "auto" {
		return hint
	}
	s := modelSlug(model)
	switch {
	case strings.Contains(s, "-chat"), strings.HasPrefix(s, "o1-mini"), strings.HasPrefix(s, "o1-preview"):
		return ""
	case strings.HasPrefix(s, "deepseek-v4"), strings.HasPrefix(s, "deepseek-flash"), strings.HasSuffix(s, "-pro") && completionTokens(s):
		return "high"
	case completionTokens(s), strings.HasPrefix(s, "gpt-oss-"), strings.HasPrefix(s, "kimi-k3"), strings.HasPrefix(s, "qwen3.8"), strings.HasPrefix(s, "qwen4"):
		return "medium"
	}
	return ""
}

func EffectiveEffort(model, setting, hint string) string {
	if setting == "" || setting == "auto" {
		return AutoEffort(model, hint)
	}
	if setting == "default" || !ValidEffort(setting) {
		return ""
	}
	return setting
}

// Shared wire format for classic chat, the FreeHand adapter, and connection tests.
type ReasoningOptions struct {
	Effort         string            `json:"reasoning_effort,omitempty"`
	Reasoning      map[string]string `json:"reasoning,omitempty"`
	Thinking       map[string]string `json:"thinking,omitempty"`
	EnableThinking *bool             `json:"enable_thinking,omitempty"`
}

func ModelReasoning(baseURL, model, effort string) ReasoningOptions {
	var opts ReasoningOptions
	if effort == "" {
		return opts
	}
	u, _ := url.Parse(baseURL)
	host := ""
	if u != nil {
		host = strings.ToLower(u.Hostname())
	}
	s := modelSlug(model)
	on := effort != "none"
	kind := "enabled"
	if !on {
		kind = "disabled"
	}
	switch {
	case host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai"):
		opts.Reasoning = map[string]string{"effort": effort}
	case host == "api.deepseek.com" || strings.HasPrefix(s, "deepseek-v4") || strings.HasPrefix(s, "deepseek-reasoner") || strings.HasPrefix(s, "deepseek-v3.2"):
		opts.Thinking = map[string]string{"type": kind}
		if on && (strings.HasPrefix(s, "deepseek-v4") || strings.HasPrefix(s, "deepseek-flash")) {
			opts.Effort = effort
		}
	case strings.HasSuffix(host, ".aliyuncs.com") || strings.HasSuffix(host, ".qwencloud.com"):
		opts.EnableThinking = &on
		if on && (strings.HasPrefix(s, "qwen3.8") || strings.HasPrefix(s, "qwen4")) {
			opts.Effort = effort
		}
	default:
		opts.Effort = effort
	}
	return opts
}

func UsesCompletionTokens(model string) bool { return completionTokens(model) }
