package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"ai-gateway/internal/config"
	"ai-gateway/internal/mockllm"
	"ai-gateway/internal/quota"
	"ai-gateway/internal/server"
	"ai-gateway/internal/store"
	"ai-gateway/internal/testdb"
)

// env 是一整套真的网关：真路由、真 MySQL（单独的测试库），只有大模型是假的。
type env struct {
	t     *testing.T
	db    *gorm.DB
	q     *quota.Service
	gw    *httptest.Server
	token string // 管理员登录
	key   string // 应用密钥
}

func setup(t *testing.T, upstream http.Handler) *env {
	t.Helper()
	db, err := testdb.Open("ai_gateway_test")
	if err != nil {
		t.Skip("连不上 MySQL，先 docker compose up -d mysql：", err)
	}
	up := httptest.NewServer(upstream)
	q := quota.New(db)
	h, err := server.New(db, &config.Config{AdminUser: "admin", AdminPassword: "pw", JWTSecret: []byte("test-secret-test-secret"),
		MasterKey: bytes.Repeat([]byte{7}, 32), CallTimeout: 5 * time.Second}, q)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: db, q: q, gw: httptest.NewServer(h)}
	t.Cleanup(func() {
		e.gw.Close()
		up.Close()
		if s, err := db.DB(); err == nil {
			_ = s.Close()
		}
	})
	var login struct{ Token string }
	e.admin("POST", "/api/login", `{"username":"admin","password":"pw"}`, 200, &login)
	e.token = login.Token
	var app struct{ Key string }
	e.admin("POST", "/api/apps", `{"name":"采购系统"}`, 200, &app)
	e.key = app.Key
	for _, id := range []string{"1", "2", "3"} {
		e.admin("PUT", "/api/providers/"+id, `{"base_url":"`+up.URL+`","enabled":true}`, 200, nil)
		e.admin("PUT", "/api/providers/"+id+"/key", `{"key":"sk-upstream-secret"}`, 200, nil)
	}
	return e
}

func (e *env) admin(method, path, body string, want int, out any) string {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.gw.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s 返回 %d，应为 %d：%s", method, path, resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s: %v", b, err)
		}
	}
	return string(b)
}

func (e *env) chat(ctx context.Context, user, body string) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", e.gw.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("X-Gateway-User", user)
	return http.DefaultClient.Do(req)
}

// do 发请求并读完，返回状态码和内容。
func (e *env) do(user, body string) (int, string) {
	e.t.Helper()
	resp, err := e.chat(context.Background(), user, body)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// settled 等所有请求结算完（响应先到、结算在后），返回明细，并核对"配额用量 = 明细加起来"。
func (e *env) settled() []store.RequestLog {
	e.t.Helper()
	var logs []store.RequestLog
	for i := 0; ; i++ {
		var n int64
		e.db.Model(&store.RequestLog{}).Where("status = 'pending'").Count(&n)
		if n == 0 {
			break
		}
		if i > 100 {
			e.t.Fatalf("还有 %d 条没结算", n)
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.db.Order("id").Find(&logs)
	var bad int64
	e.db.Raw(`SELECT COUNT(*) FROM quota_usage q LEFT JOIN
		(SELECT user_id, provider_id, day_key AS k, SUM(total_tokens) AS s FROM request_log GROUP BY 1,2,3
		 UNION ALL SELECT user_id, provider_id, month_key, SUM(total_tokens) FROM request_log GROUP BY 1,2,3) l
		ON l.user_id = q.user_id AND l.provider_id = q.provider_id AND l.k = q.period_key
		WHERE q.reserved <> 0 OR q.used <> COALESCE(l.s, 0)`).Scan(&bad)
	if bad != 0 {
		e.t.Errorf("有 %d 行配额用量和明细对不上", bad)
	}
	return logs
}

func body(model, extra string) string {
	return `{"model":"` + model + `","messages":[{"role":"user","content":"你好"}]` + extra + `}`
}

func TestThreeProviders(t *testing.T) {
	e := setup(t, &mockllm.Server{Tokens: 20})
	for _, m := range []string{"deepseek-flash", "kimi-k3", "MiniMax-M4"} {
		for _, extra := range []string{"", `,"stream":true`, `,"stream":true,"stream_options":{"include_usage":true}`} {
			code, out := e.do("zhangsan", body(m, extra))
			if code != 200 {
				t.Fatalf("%s%s: %d %s", m, extra, code, out)
			}
			if strings.Contains(extra, "stream") && !strings.HasSuffix(out, "data: [DONE]\n\n") {
				t.Errorf("%s 流没有正常结束：%q", m, out)
			}
			// 应用没要用量时，不该收到 choices 为空的那一块
			if hasEmpty := strings.Contains(out, `"choices":[]`); hasEmpty != (m == "kimi-k3" && strings.Contains(extra, "include_usage")) {
				t.Errorf("%s%s: 空 choices 块出现 = %v", m, extra, hasEmpty)
			}
		}
	}
	logs := e.settled()
	if len(logs) != 9 {
		t.Fatalf("明细 %d 条，应为 9", len(logs))
	}
	for _, l := range logs {
		if l.Status != quota.OK || l.PromptTokens != 100 || l.CachedTokens != 40 || l.CompletionTokens != 20 || l.TotalTokens != 120 || l.Estimated {
			t.Errorf("用量记错: %+v", l)
		}
	}
}

// 50 个请求同时来，额度只够 10 个：正好放行 10 个，一个也不多。
func TestConcurrentQuota(t *testing.T) {
	// 先用一个请求量出一次要预扣多少，再把上限设成 10 倍
	e := setup(t, &mockllm.Server{Tokens: 80, Delay: 5 * time.Millisecond})
	req := body("deepseek-flash", `,"stream":true,"max_tokens":80`)
	e.do("probe", req)
	one := e.settled()[0].ReservedTokens
	e.admin("PUT", "/api/quotas", `{"user_id":0,"provider_id":1,"period":"month","token_limit":`+jsonInt(one*10)+`}`, 200, nil)

	var ok, denied atomic.Int64
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for range 50 {
		wg.Go(func() {
			<-gate
			resp, err := e.chat(context.Background(), "zhangsan", req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			switch {
			case resp.StatusCode == 200:
				ok.Add(1)
			case resp.StatusCode == 403 && bytes.Contains(b, []byte("quota_exceeded")):
				denied.Add(1)
			default:
				t.Errorf("意外的响应 %d %s", resp.StatusCode, b)
			}
		})
	}
	close(gate)
	wg.Wait()
	if ok.Load() != 10 || denied.Load() != 40 {
		t.Errorf("放行 %d、拒绝 %d，应为 10、40", ok.Load(), denied.Load())
	}
	e.settled()
}

// 用户中途关掉：上游要被取消，用量按已经收到的估算，额度要还。
func TestClientDisconnect(t *testing.T) {
	var upstreamStopped atomic.Bool
	mock := &mockllm.Server{Tokens: 500, Delay: 10 * time.Millisecond}
	e := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mock.ServeHTTP(w, r)
		upstreamStopped.Store(r.Context().Err() != nil)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := e.chat(ctx, "zhangsan", body("deepseek-flash", `,"stream":true`))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadFull(resp.Body, make([]byte, 800))
	cancel()
	resp.Body.Close()
	l := e.settled()[0]
	if l.Status != quota.Canceled || !l.Estimated || l.CompletionTokens < 5 || l.CompletionTokens > 100 {
		t.Errorf("中途断开记错: %+v", l)
	}
	time.Sleep(50 * time.Millisecond)
	if !upstreamStopped.Load() {
		t.Error("上游还在继续生成")
	}
}

// 上游断在半路：应用必须能发现回答不完整。
func TestUpstreamBreaks(t *testing.T) {
	e := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"说到一半\"}}]}\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	resp, err := e.chat(context.Background(), "zhangsan", body("deepseek-flash", `,"stream":true`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("应该读到连接异常结束")
	}
	if l := e.settled()[0]; l.Status != quota.Canceled || l.CompletionTokens != 4 {
		t.Errorf("记错: %+v", l)
	}
}

func TestUpstreamErrors(t *testing.T) {
	var status int
	var reply string
	e := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	for _, c := range []struct {
		status   int
		reply    string
		want     int
		wantCode string
	}{
		{401, `{"error":{"message":"bad key sk-upstream-secret"}}`, 502, "upstream_auth"},
		{402, `{"error":{"message":"余额不足"}}`, 502, "upstream_balance"},
		{429, `{}`, 429, "upstream_rate_limit"},
		{400, `{"error":{"message":"temperature 太大"}}`, 400, "temperature 太大"},
		{503, `x`, 502, "upstream_error"},
		{302, ``, 502, "upstream_error"},
		{200, `{"base_resp":{"status_code":1008,"status_msg":"余额不足"}}`, 502, "upstream_balance"},
		{200, `<html>`, 502, "upstream_error"},
	} {
		status, reply = c.status, c.reply
		for _, extra := range []string{"", `,"stream":true`} {
			code, out := e.do("zhangsan", body("MiniMax-M4", extra))
			if code != c.want || !strings.Contains(out, c.wantCode) {
				t.Errorf("上游 %d %s → 得到 %d %s", c.status, c.reply, code, out)
			}
			if strings.Contains(out, "sk-upstream") {
				t.Error("上游密钥漏给应用了")
			}
		}
	}
	for _, l := range e.settled() {
		if l.Status != quota.Failed || l.TotalTokens != 0 {
			t.Errorf("报错不该算用量: %+v", l)
		}
		if strings.Contains(l.Error, "sk-upstream") {
			t.Error("上游密钥写进明细了")
		}
	}
}

func TestRejected(t *testing.T) {
	e := setup(t, &mockllm.Server{Tokens: 5})
	for name, c := range map[string]struct {
		user, body string
		want       int
	}{
		"没带用户名":   {"", body("deepseek-flash", ""), 400},
		"用户名有空格":  {"a b", body("deepseek-flash", ""), 400},
		"没有的模型":   {"zhangsan", body("gpt", ""), 404},
		"不是 JSON": {"zhangsan", "hello", 400},
	} {
		if code, out := e.do(c.user, c.body); code != c.want {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
	// 配额改成 0 立刻不能用；单独给张三设了就能用，李四还是不行
	e.admin("PUT", "/api/quotas", `{"user_id":0,"provider_id":1,"period":"month","token_limit":0}`, 200, nil)
	if code, _ := e.do("zhangsan", body("deepseek-flash", "")); code != 403 {
		t.Errorf("额度是 0 应该 403，得到 %d", code)
	}
	var u store.AppUser
	e.db.Where("name = 'zhangsan'").Take(&u)
	e.admin("PUT", "/api/quotas", `{"user_id":`+jsonInt(int64(u.ID))+`,"provider_id":1,"period":"day","token_limit":100000}`, 200, nil)
	if code, out := e.do("zhangsan", body("deepseek-flash", "")); code != 200 {
		t.Errorf("单独设了配额应该能用: %d %s", code, out)
	}
	if code, _ := e.do("lisi", body("deepseek-flash", "")); code != 403 {
		t.Errorf("李四用默认配额应该 403，得到 %d", code)
	}
	// 应用停用后密钥失效；没登录不能调管理接口
	e.admin("PUT", "/api/apps/1", `{"enabled":false}`, 200, nil)
	if code, _ := e.do("zhangsan", body("deepseek-flash", "")); code != 401 {
		t.Errorf("停用的应用应该 401，得到 %d", code)
	}
	e.token = "x"
	for _, p := range []string{"/api/overview", "/api/usage", "/api/providers", "/api/apps"} {
		e.admin("GET", p, "", 401, nil)
	}
}

// 网关崩溃：预扣了没结算。到时间释放，释放后再来结算不会扣第二次。
func TestSweep(t *testing.T) {
	e := setup(t, &mockllm.Server{})
	ctx := context.Background()
	rec := &store.RequestLog{RequestID: "x", AppID: 1, UserID: 1, ProviderID: 1, ModelName: "m", ReservedTokens: 5000}
	if err := e.q.Reserve(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.q.Sweep(ctx, time.Minute); n != 0 {
		t.Error("还没到时间就释放了")
	}
	time.Sleep(20 * time.Millisecond)
	if n, err := e.q.Sweep(ctx, 10*time.Millisecond); n != 1 || err != nil {
		t.Errorf("释放了 %d 条 %v，应为 1", n, err)
	}
	if err := e.q.Settle(ctx, rec.ID, quota.Result{Status: quota.OK, Usage: quota.Usage{Prompt: 999}}); err != nil {
		t.Fatal(err)
	}
	if l := e.settled()[0]; l.Status != quota.Expired || l.TotalTokens != 0 {
		t.Errorf("重复结算生效了: %+v", l)
	}
}

// 管理接口：密钥不外露，列表和总览能出数。
func TestAdmin(t *testing.T) {
	e := setup(t, &mockllm.Server{Tokens: 5})
	e.do("zhangsan", body("deepseek-flash", ""))
	e.settled()
	if out := e.admin("GET", "/api/providers", "", 200, nil); strings.Contains(out, "upstream-sec") || !strings.Contains(out, `"key_tail":"cret"`) {
		t.Error("密钥展示不对：", out)
	}
	if out := e.admin("GET", "/api/apps", "", 200, nil); strings.Contains(out, "hash") {
		t.Error("应用列表露了哈希：", out)
	}
	if out := e.admin("GET", "/api/overview", "", 200, nil); strings.Count(out, `"tokens":105`) != 4 { // 今天、本月、按家、按天
		t.Error("总览不对：", out)
	}
	if out := e.admin("GET", "/api/usage", "", 200, nil); !strings.Contains(out, `"used":105`) {
		t.Error("用户用量不对：", out)
	}
	if out := e.admin("GET", "/api/requests?user_id=1&status=ok", "", 200, nil); !strings.Contains(out, `"total":1`) || !strings.Contains(out, `"user_name":"zhangsan"`) {
		t.Error("明细不对：", out)
	}
	if out := e.admin("POST", "/api/providers/1/test", "", 200, nil); !strings.Contains(out, `"ok":true`) {
		t.Error("测试按钮不对：", out)
	}
	m := `{"name":"new","provider_id":2,"upstream_name":"k","max_output":100,"price_hit":"0","price_miss":"1.5","price_out":"2","peak_multiplier":"1","enabled":true}`
	e.admin("POST", "/api/models", m, 200, nil)
	e.admin("POST", "/api/models", m, 409, nil)
	if code, out := e.do("zhangsan", body("new", "")); code != 200 {
		t.Errorf("新加的模型用不了: %d %s", code, out)
	}
	e.admin("DELETE", "/api/quotas/1", "", 400, nil) // 默认配额不能删
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }
