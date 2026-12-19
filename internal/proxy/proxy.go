// Package proxy 是网关的主流程：认应用 → 认用户 → 找模型 → 预扣 → 转发 → 结算。
package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"ai-gateway/internal/quota"
	"ai-gateway/internal/secret"
	"ai-gateway/internal/store"
)

const (
	UserHeader = "X-Gateway-User" // 应用的后端告诉网关：这次是替谁调的
	maxBody    = 8 << 20          // 请求体、非流式响应最大 8MB
)

type Proxy struct {
	db      *gorm.DB
	quota   *quota.Service
	box     *secret.Box
	client  *http.Client
	timeout time.Duration
}

func New(db *gorm.DB, q *quota.Service, box *secret.Box, timeout time.Duration) *Proxy {
	return &Proxy{db: db, quota: q, box: box, timeout: timeout, client: &http.Client{
		// 不设 Client.Timeout，总时长由每次调用的 ctx 管
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        200,
			MaxIdleConnsPerHost: 100, // 默认只有 2，并发一高就不停地重新建连接、握手
			IdleConnTimeout:     90 * time.Second,
			ForceAttemptHTTP2:   true,
		},
		// 不跟随跳转：跳到别的地方会把密钥也带过去
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

var userRe = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

// Auth 认应用：Authorization 里的应用密钥算哈希去库里找。
func (p *Proxy) Auth(c *gin.Context) {
	key, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	var app store.App
	if ok {
		err := p.db.WithContext(c.Request.Context()).Where("key_hash = ? AND enabled = 1", secret.Hash(key)).Take(&app).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, 500, "internal", "网关内部错误")
			return
		}
	}
	if app.ID == 0 {
		fail(c, 401, "invalid_app_key", "应用密钥不对或已停用")
		return
	}
	c.Set("app", app)
}

// Models GET /v1/models：现在能用哪些模型。
func (p *Proxy) Models(c *gin.Context) {
	var names []string
	if err := p.db.WithContext(c.Request.Context()).Table("model m").Joins("JOIN provider p ON p.id = m.provider_id").
		Where("m.enabled = 1 AND p.enabled = 1 AND p.key_cipher IS NOT NULL").Order("m.name").Pluck("m.name", &names).Error; err != nil {
		fail(c, 500, "internal", "网关内部错误")
		return
	}
	data := []gin.H{}
	for _, n := range names {
		data = append(data, gin.H{"id": n, "object": "model"})
	}
	c.JSON(200, gin.H{"object": "list", "data": data})
}

// Chat POST /v1/chat/completions
func (p *Proxy) Chat(c *gin.Context) {
	start := time.Now()
	reqCtx := c.Request.Context()
	app := c.MustGet("app").(store.App)

	// ---- 认用户 ----
	userName := c.GetHeader(UserHeader)
	if !userRe.MatchString(userName) {
		fail(c, 400, "invalid_user", "请求头 "+UserHeader+" 必填，1～64 位字母、数字或 . _ @ -")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBody))
	if err != nil {
		fail(c, 400, "invalid_request", "请求体读不出来或超过 8MB")
		return
	}
	req, err := parseRequest(body)
	if err != nil {
		fail(c, 400, "invalid_request", err.Error())
		return
	}

	// ---- 找模型 ----
	model, prov, apiKey, ok := p.findModel(c, req.Model)
	if !ok {
		return
	}
	dialect, ok := Dialects[prov.Kind]
	if !ok {
		fail(c, 500, "internal", "不认识的 API 种类 "+prov.Kind)
		return
	}
	user, err := store.EnsureUser(p.db.WithContext(reqCtx), app.ID, userName)
	if err != nil {
		internal(c, "登记用户", err)
		return
	}

	// ---- 预扣 ----
	estPrompt := req.estimatePrompt()
	rec := &store.RequestLog{
		RequestID: newID(), AppID: app.ID, UserID: user.ID, ProviderID: prov.ID, ModelName: model.Name,
		Stream: req.Stream, ReservedTokens: estPrompt + req.limitOutput(dialect, model.MaxOutput),
	}
	c.Header("X-Request-ID", rec.RequestID)
	switch err := p.quota.Reserve(reqCtx, rec); {
	case errors.Is(err, quota.ErrExceeded):
		// 用 403 不用 429：很多客户端看到 429 会自动重试，而额度用完重试多少次都没用
		fail(c, 403, "quota_exceeded", userName+" 在 "+prov.Name+" 的额度不够了")
		return
	case errors.Is(err, quota.ErrNoQuota):
		fail(c, 403, "quota_exceeded", userName+" 没有 "+prov.Name+" 的配额")
		return
	case err != nil:
		internal(c, "预扣", err)
		return
	}

	// ---- 结算 ---- 用 defer：后面不管从哪里返回，哪怕 panic，占住的额度都会还
	res := quota.Result{Status: quota.Failed}
	defer func() {
		res.DurationMs = time.Since(start).Milliseconds()
		res.Cost = cost(model, res.Usage, start)
		// WithoutCancel：用户已经断开时请求的 ctx 也取消了，但账还是要记
		ctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), 10*time.Second)
		defer cancel()
		if err := p.quota.Settle(ctx, rec.ID, res); err != nil {
			slog.Error("结算失败，额度会在超时后释放", "request_id", rec.RequestID, "err", err)
		}
	}()

	// ---- 转发 ----
	// 流式：用户断开就取消上游，不再为没人看的内容花钱。
	// 非流式：中途取消拿不到任何用量，上游却可能照样收费，所以让它跑完，把真实用量记下来
	base := reqCtx
	if !req.Stream {
		base = context.WithoutCancel(reqCtx)
	}
	ctx, cancel := context.WithTimeout(base, p.timeout)
	defer cancel()

	out, err := req.encode(model.UpstreamName)
	if err != nil {
		res.Error = err.Error()
		fail(c, 400, "invalid_request", "请求体编码失败")
		return
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(prov.BaseURL, "/")+"/chat/completions", bytes.NewReader(out))
	if err != nil {
		res.Error = err.Error()
		fail(c, 502, "upstream_error", "上游地址不对")
		return
	}
	// 只带需要的头。应用发来的头不转过去：里面有应用密钥和用户名
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := p.client.Do(upReq)
	if err != nil {
		res.Error = err.Error()
		if reqCtx.Err() != nil { // 请求已经发出去、还没收到回答用户就走了：输入按估算的记
			res.Status, res.Estimated, res.Usage = quota.Canceled, true, quota.Usage{Prompt: estPrompt}
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			fail(c, 504, "upstream_timeout", prov.Name+" 太久没有回答")
			return
		}
		fail(c, 502, "upstream_error", "连不上 "+prov.Name)
		return
	}
	defer resp.Body.Close()

	// 要了流式但上游回的是一整段 JSON，多半是报错，按非流式处理
	if resp.StatusCode == 200 && req.Stream && !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		p.relayStream(c, resp, req, &res, start, estPrompt)
		return
	}
	p.relayWhole(c, resp, prov, apiKey, &res, start, estPrompt)
}

// findModel 按模型名找到模型、哪一家、解密后的密钥。每次都查库，所以在页面上改了立刻生效。
func (p *Proxy) findModel(c *gin.Context, name string) (m store.Model, prov store.Provider, key string, ok bool) {
	db := p.db.WithContext(c.Request.Context())
	err := db.Where("name = ? AND enabled = 1", name).Take(&m).Error
	if err == nil {
		err = db.Where("id = ? AND enabled = 1", m.ProviderID).Take(&prov).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "model_not_found", "没有模型 "+name+"，或已停用")
		return
	}
	if err != nil {
		internal(c, "查模型", err)
		return
	}
	if len(prov.KeyCipher) == 0 {
		fail(c, 503, "provider_not_configured", prov.Name+" 还没有填 API 密钥")
		return
	}
	if key, err = p.box.Open(prov.KeyCipher); err != nil {
		internal(c, "解密 "+prov.Name+" 的密钥", err)
		return
	}
	return m, prov, key, true
}

// relayStream 流式：上游来一行就往回写一行，同时从里面认出用量。
func (p *Proxy) relayStream(c *gin.Context, resp *http.Response, req *request, res *quota.Result, start time.Time, estPrompt int64) {
	h := c.Writer.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // 前面有 nginx 时叫它别攒着
	c.Status(200)

	var usage *rawUsage
	var outTokens int64                              // 估算的输出，拿不到真实用量时用
	done, finished, skipBlank := false, false, false // done：收到 [DONE]；finished：收到 finish_reason
	var readErr, writeErr error

	br := bufio.NewReaderSize(resp.Body, 32<<10)
	for {
		line, err := br.ReadBytes('\n')
		if data, isData := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); isData {
			data = bytes.TrimSpace(data)
			if bytes.Equal(data, []byte("[DONE]")) {
				done = true
			} else if pl, perr := parsePayload(data); perr == nil {
				if pl.Usage != nil {
					usage = pl.Usage
				}
				if code, msg := pl.miniMaxError(); code != 0 {
					res.Error = "流式中途报错 " + msg
				}
				for _, ch := range pl.Choices {
					finished = finished || ch.FinishReason != ""
				}
				if n := pl.tokens(); n > 0 {
					if outTokens == 0 {
						res.FirstTokenMs = time.Since(start).Milliseconds()
					}
					outTokens += n
				}
				// Kimi 的用量单独占一块、choices 是空的。应用没要用量就别转给它，
				// 有的客户端直接取 choices[0] 会崩
				if len(pl.Choices) == 0 && pl.Usage != nil && !req.wantUsage {
					skipBlank = true
					continue
				}
			}
		}
		blank := len(bytes.TrimSpace(line)) == 0
		if blank && skipBlank { // 跟着上面跳过的那块走的空行
			skipBlank = false
			line = nil
		}
		if len(line) > 0 {
			if _, writeErr = c.Writer.Write(line); writeErr != nil {
				break
			}
			if blank {
				c.Writer.Flush() // 空行表示一块结束，马上推出去
			}
		}
		if err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
	}
	// MiniMax 说完就正常结束，不发 [DONE]。模型已经给了结束原因、连接也是正常关的，就算完整，
	// 替它补上 [DONE]，应用看到的三家就一样了。只断了连接、没有结束原因的，仍然算中途断开
	if !done && finished && readErr == nil && writeErr == nil && res.Error == "" {
		done = true
		_, writeErr = io.WriteString(c.Writer, "\ndata: [DONE]\n\n")
	}
	c.Writer.Flush()

	if usage != nil {
		res.Usage = usage.normalize()
	} else {
		res.Estimated = true
		res.Usage = quota.Usage{Prompt: estPrompt, Completion: outTokens}
	}
	switch {
	case done && res.Error == "":
		res.Status = quota.OK
	case c.Request.Context().Err() != nil || writeErr != nil:
		res.Status, res.Error = quota.Canceled, "用户中途断开"
	default:
		// 上游断在半路。200 早就发出去了，没法再改状态码；直接掐断连接，
		// 应用那边会读到"连接异常结束"，不会把半句话当成完整回答
		res.Status = quota.Canceled
		if res.Error == "" {
			res.Error = "上游中途断开"
			if readErr != nil {
				res.Error += "：" + readErr.Error()
			}
		}
		abort(c.Writer)
	}
}

// abort 直接关掉和应用之间的连接。gin 在写过内容后不让接管连接，所以先取出它包着的那一层。
func abort(w http.ResponseWriter) {
	if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		w = u.Unwrap()
	}
	if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
		_ = conn.Close()
	}
}

// relayWhole 非流式，以及上游的所有报错：整段读完再转回去。
func (p *Proxy) relayWhole(c *gin.Context, resp *http.Response, prov store.Provider, apiKey string, res *quota.Result, start time.Time, estPrompt int64) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		res.Error = "读上游响应：" + err.Error()
		if resp.StatusCode == 200 {
			res.Status, res.Estimated, res.Usage = quota.Canceled, true, quota.Usage{Prompt: estPrompt}
		}
		fail(c, 502, "upstream_error", prov.Name+" 的响应中途断了")
		return
	}
	pl, perr := parsePayload(body)
	status, msg := resp.StatusCode, string(body)
	if code, m := pl.miniMaxError(); status == 200 && code != 0 {
		status, msg = code, m
	}

	if status == 200 {
		if perr != nil || len(pl.Choices) == 0 {
			res.Error = "上游返回的不是聊天结果：" + msg
			fail(c, 502, "upstream_error", prov.Name+" 返回了看不懂的内容")
			return
		}
		res.Status = quota.OK
		res.FirstTokenMs = time.Since(start).Milliseconds()
		if pl.Usage != nil {
			res.Usage = pl.Usage.normalize()
		} else {
			res.Estimated, res.Usage = true, quota.Usage{Prompt: estPrompt, Completion: pl.tokens()}
		}
		c.Data(200, "application/json", body)
		return
	}

	res.Error = strings.ReplaceAll(http.StatusText(status)+" "+msg, apiKey, "***")
	slog.Warn("上游报错", "provider", prov.Name, "status", status)
	switch {
	case status == 401 || status == 403:
		// 是网关的密钥有问题，不是应用的错。原样返回 401 会让应用以为自己的密钥不对
		fail(c, 502, "upstream_auth", prov.Name+" 不认网关的 API 密钥，请管理员检查")
	case status == 402:
		fail(c, 502, "upstream_balance", prov.Name+" 账号余额不足，请管理员充值")
	case status == 429:
		fail(c, 429, "upstream_rate_limit", prov.Name+" 限流了，稍后再试")
	case status >= 400 && status < 500:
		fail(c, status, "upstream_rejected", errMessage(body, msg)) // 参数问题，原话告诉应用才好改
	default:
		fail(c, 502, "upstream_error", prov.Name+" 暂时不可用")
	}
}

// errMessage 取出上游 {"error":{"message":...}} 里的那句话。
func errMessage(body []byte, def string) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	if r := []rune(def); len(r) > 300 {
		return string(r[:300])
	}
	return def
}

// fail 按 OpenAI 的格式返回错误，现成的客户端都能解析。
func fail(c *gin.Context, status int, code, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "type": "gateway_error", "message": msg}})
}

func internal(c *gin.Context, what string, err error) {
	slog.Error(what+"失败", "err", err)
	fail(c, 500, "internal", "网关内部错误")
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Test 管理页面的"测试"按钮：直接用这家的密钥发一次很小的请求，不经过配额。
func (p *Proxy) Test(ctx context.Context, prov store.Provider, m store.Model) (time.Duration, error) {
	key, err := p.box.Open(prov.KeyCipher)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := parseRequest([]byte(`{"model":"x","messages":[{"role":"user","content":"回复：好"}],"max_tokens":32}`))
	if err != nil {
		return 0, err
	}
	req.limitOutput(Dialects[prov.Kind], 32)
	body, err := req.encode(m.UpstreamName)
	if err != nil {
		return 0, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(prov.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+key)
	start := time.Now()
	resp, err := p.client.Do(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, err
	}
	pl, _ := parsePayload(b)
	if code, msg := pl.miniMaxError(); code != 0 {
		return 0, errors.New(msg)
	}
	if resp.StatusCode != 200 {
		return 0, errors.New(resp.Status + "：" + strings.ReplaceAll(errMessage(b, string(b)), key, "***"))
	}
	if len(pl.Choices) == 0 {
		return 0, errors.New("返回的不是聊天结果，检查一下地址")
	}
	return time.Since(start), nil
}
