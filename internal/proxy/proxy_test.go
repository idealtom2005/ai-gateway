package proxy

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"ai-gateway/internal/quota"
	"ai-gateway/internal/store"
)

// 三家的用量字段写法不同，都要能认出来。样例照官方文档写。
func TestUsage(t *testing.T) {
	cases := []struct {
		name, body string
		want       quota.Usage
	}{
		{"DeepSeek", `{"choices":[{"delta":{}}],"usage":{"prompt_tokens":100,"completion_tokens":50,"prompt_cache_hit_tokens":64,"prompt_cache_miss_tokens":36,"completion_tokens_details":{"reasoning_tokens":30}}}`,
			quota.Usage{Prompt: 100, Cached: 64, Completion: 50, Reasoning: 30}},
		{"Kimi 单独一块", `{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":50,"prompt_tokens_details":{"cached_tokens":20,"cache_write_tokens":10}}}`,
			quota.Usage{Prompt: 100, Cached: 20, Completion: 50}},
		{"MiniMax", `{"choices":[{"message":{}}],"usage":{"total_tokens":473,"total_characters":0,"prompt_tokens":170,"completion_tokens":303,"prompt_tokens_details":{"cached_tokens":157}},"base_resp":{"status_code":0}}`,
			quota.Usage{Prompt: 170, Cached: 157, Completion: 303}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := parsePayload([]byte(c.body))
			if err != nil || p.Usage == nil {
				t.Fatalf("没认出用量: %v", err)
			}
			if got := p.Usage.normalize(); got != c.want {
				t.Errorf("得到 %+v，应为 %+v", got, c.want)
			}
		})
	}
}

// 改写请求：不认识的字段原样保留，输出上限取小的、放进这一家认的参数名里。
func TestRewrite(t *testing.T) {
	cases := []struct {
		name, body, kind string
		wantLimit        int64
		has, hasNot      []string
	}{
		{"没写上限用模型的", `{"model":"a","messages":[{}],"reasoning_effort":"low"}`, "deepseek", 1000, []string{"max_tokens", "reasoning_effort"}, []string{"stream_options"}},
		{"应用要得更少", `{"model":"a","messages":[{}],"max_tokens":10}`, "kimi", 10, []string{"max_completion_tokens"}, []string{"max_tokens"}},
		{"应用要得太多", `{"model":"a","messages":[{}],"max_completion_tokens":99999,"stream":true}`, "deepseek", 1000, []string{"max_tokens", "stream_options"}, []string{"max_completion_tokens"}},
		{"负数当没写", `{"model":"a","messages":[{}],"max_tokens":-5}`, "deepseek", 1000, []string{"max_tokens"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := parseRequest([]byte(c.body))
			if err != nil {
				t.Fatal(err)
			}
			if got := r.limitOutput(Dialects[c.kind], 1000); got != c.wantLimit {
				t.Errorf("上限 %d，应为 %d", got, c.wantLimit)
			}
			b, _ := r.encode("upstream-x")
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			if m["model"] != "upstream-x" {
				t.Errorf("模型名没换: %v", m["model"])
			}
			for _, k := range c.has {
				if _, ok := m[k]; !ok {
					t.Errorf("少了 %s", k)
				}
			}
			for _, k := range c.hasNot {
				if _, ok := m[k]; ok {
					t.Errorf("不该有 %s", k)
				}
			}
		})
	}
	for _, bad := range []string{``, `[]`, `null`, `{}`, `{"model":"a"}`, `{"model":"a","messages":[{}],"n":5}`} {
		if _, err := parseRequest([]byte(bad)); err == nil {
			t.Errorf("%q 应该被拒绝", bad)
		}
	}
}

func TestCost(t *testing.T) {
	m := store.Model{PriceHit: decimal.RequireFromString("0.02"), PriceMiss: decimal.NewFromInt(1), PriceOut: decimal.NewFromInt(4), PeakMultiplier: decimal.NewFromInt(2)}
	u := quota.Usage{Prompt: 1_000_000, Cached: 500_000, Completion: 1_000_000, Reasoning: 900_000}
	// 2026-12-18 是周五，12-19 是周六
	for at, want := range map[string]string{
		"2026-12-18T08:59:00+08:00": "4.51", "2026-12-18T09:00:00+08:00": "9.02", "2026-12-18T12:00:00+08:00": "4.51",
		"2026-12-18T17:59:00+08:00": "9.02", "2026-12-19T10:00:00+08:00": "4.51",
	} {
		ts, _ := time.Parse(time.RFC3339, at)
		if got := cost(m, u, ts); !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("%s 算出 %s，应为 %s", at, got, want)
		}
	}
}
