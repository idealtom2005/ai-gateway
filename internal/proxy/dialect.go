package proxy

import (
	"encoding/json"
	"fmt"
	"net/http"

	"ai-gateway/internal/quota"
)

// 三家都是 OpenAI 格式，但有细小差别。差别全部收在这个文件里，转发的主流程不出现"如果是 Kimi"。

// Dialect 是一家 API 和标准格式不一样的地方。
type Dialect struct {
	OutputField string // "最多生成多少 token"这个参数叫什么
}

// Dialects 支持的种类，provider.kind 必须是其中之一。
var Dialects = map[string]Dialect{
	"deepseek": {OutputField: "max_tokens"},
	"kimi":     {OutputField: "max_completion_tokens"}, // max_tokens 已弃用
	"minimax":  {OutputField: "max_completion_tokens"},
}

// rawUsage 把三家的用量字段合在一起解析，没有的字段就是 0。
type rawUsage struct {
	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"` // DeepSeek 自己的字段，和 cached_tokens 相同
	PromptDetails        struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u rawUsage) normalize() quota.Usage {
	return quota.Usage{
		Prompt: u.PromptTokens, Completion: u.CompletionTokens, Reasoning: u.CompletionDetails.ReasoningTokens,
		Cached: min(u.PromptTokens, max(u.PromptCacheHitTokens, u.PromptDetails.CachedTokens)),
	}
}

type outText struct {
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
	ToolCalls        []struct {
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// payload 是响应里网关关心的部分：流式的一块（delta）和非流式的整个响应（message）都用它解析。
type payload struct {
	Choices []struct {
		Delta   outText `json:"delta"`
		Message outText `json:"message"`
		// 非空表示模型说完了（stop、length、tool_calls……）
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage    *rawUsage `json:"usage"`
	BaseResp *struct { // MiniMax：HTTP 状态码之外，自己的错误码放在这里
		StatusCode int    `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	} `json:"base_resp"`
}

func parsePayload(b []byte) (p payload, err error) {
	err = json.Unmarshal(b, &p)
	return
}

// tokens 估算这一块里生成了多少 token，拿不到真实用量时才用。
func (p payload) tokens() int64 {
	var n int64
	for _, c := range p.Choices {
		for _, t := range []outText{c.Delta, c.Message} {
			n += textTokens(t.Content) + textTokens(t.ReasoningContent)
			for _, tc := range t.ToolCalls {
				n += textTokens(tc.Function.Name) + textTokens(tc.Function.Arguments)
			}
		}
	}
	return n
}

// miniMaxError 把 MiniMax 放在响应体里的错误码翻成等价的 HTTP 状态码；0 表示没有错误。
func (p payload) miniMaxError() (int, string) {
	if p.BaseResp == nil || p.BaseResp.StatusCode == 0 {
		return 0, ""
	}
	msg := fmt.Sprintf("%d %s", p.BaseResp.StatusCode, p.BaseResp.StatusMsg)
	switch p.BaseResp.StatusCode {
	case 1008:
		return http.StatusPaymentRequired, msg
	case 1002, 2045, 2062:
		return http.StatusTooManyRequests, msg
	case 1004, 2049:
		return http.StatusUnauthorized, msg
	case 2013:
		return http.StatusBadRequest, msg
	}
	return http.StatusBadGateway, msg
}

// textTokens 粗略估算：一个汉字算 1 个 token，英文数字 3 个字符算 1 个。故意偏多一点。
func textTokens(s string) int64 {
	var ascii, other int64
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	return other + (ascii+2)/3
}
