package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// request 是应用发来的请求。没有定义成完整的结构体，而是留着原样的 map：
// 网关只改几个字段，其他的（工具、温度、各家自己的参数）不认识也原样转过去。
type request struct {
	fields    map[string]json.RawMessage
	Model     string
	Stream    bool
	wantUsage bool // 应用自己有没有要流式用量
}

func parseRequest(body []byte) (*request, error) {
	r := &request{}
	if err := json.Unmarshal(body, &r.fields); err != nil || r.fields == nil {
		return nil, errors.New("请求体不是 JSON 对象")
	}
	var known struct {
		Model         string            `json:"model"`
		Stream        bool              `json:"stream"`
		N             *int              `json:"n"`
		Messages      []json.RawMessage `json:"messages"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.Unmarshal(body, &known); err != nil {
		return nil, fmt.Errorf("请求体格式不对: %w", err)
	}
	if known.Model == "" || len(known.Messages) == 0 {
		return nil, errors.New("model 和 messages 必填")
	}
	if known.N != nil && *known.N != 1 {
		return nil, errors.New("n 只支持 1") // 一次要好几个回答会让用量成倍增加，预扣就不准了
	}
	r.Model, r.Stream, r.wantUsage = known.Model, known.Stream, known.StreamOptions.IncludeUsage
	return r, nil
}

// estimatePrompt 估算输入有多少 token：按对话和工具说明的长度。真实数字要等上游返回。
func (r *request) estimatePrompt() int64 {
	var n int64 = 20
	for _, k := range []string{"messages", "tools"} {
		var compact bytes.Buffer
		if json.Compact(&compact, r.fields[k]) == nil {
			n += textTokens(compact.String())
		}
	}
	return n
}

// limitOutput 定下这次最多生成多少 token：应用要的和模型上限取小的。
// 并把它写进请求，上游就不会生成得比预扣的多。
func (r *request) limitOutput(d Dialect, maxOutput int64) int64 {
	limit := maxOutput
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		var v int64
		if json.Unmarshal(r.fields[k], &v) == nil && v > 0 {
			limit = min(limit, v)
		}
		delete(r.fields, k)
	}
	r.set(d.OutputField, limit)
	return limit
}

// encode 换上上游的模型名，流式时一定要求返回用量，然后重新编码。
func (r *request) encode(upstreamModel string) ([]byte, error) {
	r.set("model", upstreamModel)
	if r.Stream {
		r.set("stream_options", map[string]bool{"include_usage": true})
	} else {
		delete(r.fields, "stream_options") // 非流式带这个参数 DeepSeek 会报 400
	}
	return json.Marshal(r.fields)
}

func (r *request) set(k string, v any) {
	b, _ := json.Marshal(v) // 只传数字、字符串、简单 map，不会出错
	r.fields[k] = b
}
