// Package mockllm 是假的大模型：接口格式和三家一样，回答固定，用量可控，不花钱。测试和对比实验用。
//
// 用量返回的方式跟着模型名走：kimi 开头的单独发一块 choices 为空的用量（要带 include_usage 才发），
// 其他的放在最后一块里。密钥填 bad-key 返回 401，no-balance 返回 402。
package mockllm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Server struct {
	Tokens int           // 每次回答生成多少 token（一块一个）
	Delay  time.Duration // 两块之间隔多久
}

type request struct {
	Model               string          `json:"model"`
	Messages            json.RawMessage `json:"messages"`
	Stream              bool            `json:"stream"`
	MaxTokens           int             `json:"max_tokens"`
	MaxCompletionTokens int             `json:"max_completion_tokens"`
	StreamOptions       struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

const PromptTokens = 100 // 输入固定算 100 token，其中 40 命中缓存

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	switch strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") {
	case "bad-key":
		http.Error(w, `{"error":{"message":"invalid api key"}}`, 401)
		return
	case "no-balance":
		http.Error(w, `{"error":{"message":"Insufficient Balance"}}`, 402)
		return
	}
	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":{"message":"bad json"}}`, 400)
		return
	}
	n, finish := s.Tokens, "stop"
	if limit := max(req.MaxTokens, req.MaxCompletionTokens); limit > 0 && n > limit {
		n, finish = limit, "length"
	}
	usage := fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"prompt_tokens_details":{"cached_tokens":40}}`, PromptTokens, n, PromptTokens+n)

	if !req.Stream {
		time.Sleep(time.Duration(n) * s.Delay)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"mock","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":%q}],"usage":%s}`,
			req.Model, strings.Repeat("好", n), finish, usage)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(data string) {
		fmt.Fprintf(w, "data: %s\n\n", data)
		w.(http.Flusher).Flush()
	}
	for range n {
		select {
		case <-r.Context().Done(): // 网关断开了，不再生成
			return
		case <-time.After(s.Delay):
		}
		send(`{"id":"mock","choices":[{"index":0,"delta":{"content":"好"},"finish_reason":null}]}`)
	}
	last := fmt.Sprintf(`{"id":"mock","choices":[{"index":0,"delta":{},"finish_reason":%q}]`, finish)
	if strings.HasPrefix(req.Model, "kimi") {
		send(last + "}")
		if req.StreamOptions.IncludeUsage {
			send(`{"id":"mock","choices":[],"usage":` + usage + `}`)
		}
	} else {
		send(last + `,"usage":` + usage + `}`)
	}
	if !strings.HasPrefix(req.Model, "MiniMax") { // 真的 MiniMax-M3 就不发 [DONE]，说完直接结束（12/19 实测）
		send("[DONE]")
	}
}
