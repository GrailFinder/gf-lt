package models

import "strings"

// ThinkingConfig is DeepSeek's top-level thinking switch:
// {"type":"enabled"} or {"type":"disabled"}.
type ThinkingConfig struct {
	Type string `json:"type"`
}

type DSChatReq struct {
	Messages         []RoleMsg       `json:"messages"`
	Model            string          `json:"model"`
	Stream           bool            `json:"stream"`
	FrequencyPenalty int             `json:"frequency_penalty"`
	MaxTokens        int             `json:"max_tokens"`
	PresencePenalty  int             `json:"presence_penalty"`
	Temperature      float32         `json:"temperature"`
	TopP             float32         `json:"top_p"`
	Thinking         *ThinkingConfig `json:"thinking,omitempty"`
	ReasoningEffort  string          `json:"reasoning_effort,omitempty"`
	// ResponseFormat   struct {
	// 	Type string `json:"type"`
	// } `json:"response_format"`
	// Stop          any    `json:"stop"`
	// StreamOptions any     `json:"stream_options"`
	// Tools         any     `json:"tools"`
	// ToolChoice    string  `json:"tool_choice"`
	// Logprobs      bool    `json:"logprobs"`
	// TopLogprobs   any     `json:"top_logprobs"`
}

// IsDeepSeekModel reports whether a model id belongs to the DeepSeek family.
func IsDeepSeekModel(model string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(model)), "deepseek")
}

// DeepSeekReasoningPlan maps the configured ReasoningEffort onto DeepSeek's
// top-level thinking/reasoning_effort fields. DeepSeek V4 has two candidate
// effort levels, high and max (V4.1 Flash also low); medium/minimal are clamped
// the same way pi's model catalog does: V4.1 Flash medium -> high, V4 Pro
// low/medium -> high.
//
// An empty effort, "none" or "off" disables thinking. V4.1 Flash has no off
// level in the catalog, so the thinking field is omitted there instead of
// sending an explicit disabled switch.
func DeepSeekReasoningPlan(model, effort string) (*ThinkingConfig, string) {
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	e := strings.ToLower(strings.TrimSpace(effort))
	if e == "" || e == "none" || e == "off" {
		if strings.Contains(lowerModel, "deepseek-v4.1") {
			return nil, ""
		}
		return &ThinkingConfig{Type: "disabled"}, ""
	}
	mapped := "high"
	if strings.Contains(lowerModel, "deepseek-v4-pro") {
		switch e {
		case "max", "xhigh":
			mapped = "max"
		case "high":
			mapped = "high"
		default: // low, minimal, medium, unknown
			mapped = "high"
		}
	} else {
		switch e {
		case "minimal", "low":
			mapped = "low"
		case "medium", "high":
			mapped = "high"
		case "xhigh", "max":
			mapped = "max"
		default:
			mapped = "high"
		}
	}
	return &ThinkingConfig{Type: "enabled"}, mapped
}

// thinkingText extracts the combined contents of <think> blocks.
func thinkingText(text string) string {
	matches := ThinkRE.FindAllString(text, -1)
	if len(matches) == 0 {
		return ""
	}
	parts := make([]string, 0, len(matches))
	for _, match := range matches {
		inner := strings.TrimPrefix(match, "<think>")
		inner = strings.TrimSuffix(inner, "</think>")
		inner = strings.TrimSpace(inner)
		if inner != "" {
			parts = append(parts, inner)
		}
	}
	return strings.Join(parts, "\n")
}

// PrepareDeepSeekMessages adapts API-copy messages for DeepSeek V4:
//   - strips the non-standard stats field from every message
//   - sets reasoning_content on every assistant message (DeepSeek V4 requires
//     the field even when empty)
//   - when preserveThinking is true, moves <think> text out of content into
//     reasoning_content so prior reasoning is replayed natively instead of as
//     literal tags
func PrepareDeepSeekMessages(msgs []RoleMsg, preserveThinking bool) {
	for i := range msgs {
		m := &msgs[i]
		m.Stats = nil
		if m.Role != "assistant" {
			continue
		}
		m.IncludeReasoningContent = true
		if !preserveThinking {
			m.ReasoningContent = ""
			continue
		}
		text := m.GetText()
		thinking := thinkingText(text)
		if thinking != "" {
			m.ReasoningContent = thinking
		}
		if strings.Contains(text, "<think>") {
			m.SetText(strings.TrimSpace(ThinkRE.ReplaceAllString(text, "")))
		}
	}
}

func NewDSChatReq(cb ChatBody) DSChatReq {
	return DSChatReq{
		Messages:         cb.Messages,
		Model:            cb.Model,
		Stream:           cb.Stream,
		MaxTokens:        2048,
		PresencePenalty:  0,
		FrequencyPenalty: 0,
		Temperature:      1.0,
		TopP:             1.0,
	}
}

type DSCompletionReq struct {
	Model            string `json:"model"`
	Prompt           string `json:"prompt"`
	Echo             bool   `json:"echo"`
	FrequencyPenalty int    `json:"frequency_penalty"`
	// Logprobs         int     `json:"logprobs"`
	MaxTokens       int     `json:"max_tokens"`
	PresencePenalty int     `json:"presence_penalty"`
	Stop            any     `json:"stop"`
	Stream          bool    `json:"stream"`
	StreamOptions   any     `json:"stream_options"`
	Suffix          any     `json:"suffix"`
	Temperature     float32 `json:"temperature"`
	TopP            float32 `json:"top_p"`
}

func NewDSCompletionReq(prompt, model string, temp float32, stopSlice []string) DSCompletionReq {
	return DSCompletionReq{
		Model:            model,
		Prompt:           prompt,
		Temperature:      temp,
		Stream:           true,
		Echo:             false,
		MaxTokens:        2048,
		PresencePenalty:  0,
		FrequencyPenalty: 0,
		TopP:             1.0,
		Stop:             stopSlice,
	}
}

type DSCompletionResp struct {
	ID      string `json:"id"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Index        int    `json:"index"`
		Logprobs     struct {
			TextOffset    []int    `json:"text_offset"`
			TokenLogprobs []int    `json:"token_logprobs"`
			Tokens        []string `json:"tokens"`
			TopLogprobs   []struct {
			} `json:"top_logprobs"`
		} `json:"logprobs"`
		Text string `json:"text"`
	} `json:"choices"`
	Created           int    `json:"created"`
	Model             string `json:"model"`
	SystemFingerprint string `json:"system_fingerprint"`
	Object            string `json:"object"`
	Usage             struct {
		CompletionTokens        int `json:"completion_tokens"`
		PromptTokens            int `json:"prompt_tokens"`
		PromptCacheHitTokens    int `json:"prompt_cache_hit_tokens"`
		PromptCacheMissTokens   int `json:"prompt_cache_miss_tokens"`
		TotalTokens             int `json:"total_tokens"`
		CompletionTokensDetails struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

type DSChatResp struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
			Role    any    `json:"role"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
		Index        int    `json:"index"`
		Logprobs     any    `json:"logprobs"`
	} `json:"choices"`
	Created           int    `json:"created"`
	ID                string `json:"id"`
	Model             string `json:"model"`
	Object            string `json:"object"`
	SystemFingerprint string `json:"system_fingerprint"`
	Usage             struct {
		CompletionTokens int `json:"completion_tokens"`
		PromptTokens     int `json:"prompt_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

type DSChatStreamResp struct {
	ID                string `json:"id"`
	Object            string `json:"object"`
	Created           int    `json:"created"`
	Model             string `json:"model"`
	SystemFingerprint string `json:"system_fingerprint"`
	Choices           []struct {
		Index int `json:"index"`
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
		Logprobs     any    `json:"logprobs"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

type DSBalance struct {
	IsAvailable  bool `json:"is_available"`
	BalanceInfos []struct {
		Currency        string `json:"currency"`
		TotalBalance    string `json:"total_balance"`
		GrantedBalance  string `json:"granted_balance"`
		ToppedUpBalance string `json:"topped_up_balance"`
	} `json:"balance_infos"`
}
