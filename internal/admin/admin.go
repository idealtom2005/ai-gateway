// Package admin 是管理页面用的接口：登录、看用量、设配额、管模型、密钥和应用。
package admin

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ai-gateway/internal/config"
	"ai-gateway/internal/proxy"
	"ai-gateway/internal/secret"
	"ai-gateway/internal/store"
)

type Admin struct {
	db    *gorm.DB
	cfg   *config.Config
	box   *secret.Box
	proxy *proxy.Proxy
}

func New(db *gorm.DB, cfg *config.Config, box *secret.Box, p *proxy.Proxy) *Admin {
	return &Admin{db, cfg, box, p}
}

func (a *Admin) Routes(r *gin.RouterGroup) {
	r.POST("/login", a.login)
	g := r.Group("", a.auth)
	g.GET("/overview", a.overview)
	g.GET("/usage", a.usage)
	g.GET("/requests", a.requests)
	g.GET("/users", a.users)
	g.GET("/quotas", a.quotas)
	g.PUT("/quotas", a.saveQuota)
	g.DELETE("/quotas/:id", a.deleteQuota)
	g.GET("/providers", a.providers)
	g.PUT("/providers/:id", a.updateProvider)
	g.PUT("/providers/:id/key", a.setKey)
	g.POST("/providers/:id/test", a.testProvider)
	g.GET("/models", a.models)
	g.POST("/models", a.createModel)
	g.PUT("/models/:id", a.updateModel)
	g.GET("/apps", a.apps)
	g.POST("/apps", a.createApp)
	g.PUT("/apps/:id", a.updateApp)
}

// ---------- 登录 ----------

const tokenTTL = 12 * time.Hour

func (a *Admin) login(c *gin.Context) {
	var in struct{ Username, Password string }
	if !bind(c, &in) {
		return
	}
	// 先各算一次哈希再用固定时间比较：不管错在第几个字符，花的时间都一样，没法靠计时猜密码
	same := func(x, y string) int {
		hx, hy := sha256.Sum256([]byte(x)), sha256.Sum256([]byte(y))
		return subtle.ConstantTimeCompare(hx[:], hy[:])
	}
	if same(in.Username, a.cfg.AdminUser)&same(in.Password, a.cfg.AdminPassword) != 1 {
		time.Sleep(time.Second) // 拖慢暴力试密码
		bad(c, 401, "账号或密码不对")
		return
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject: in.Username, ExpiresAt: jwt.NewNumericDate(time.Now().Add(tokenTTL)),
	}).SignedString(a.cfg.JWTSecret)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"token": tok})
}

func (a *Admin) auth(c *gin.Context) {
	raw, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	_, err := jwt.ParseWithClaims(raw, &jwt.RegisteredClaims{}, func(*jwt.Token) (any, error) { return a.cfg.JWTSecret, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		bad(c, 401, "请重新登录")
	}
}

// ---------- 用量 ----------

// Sums 要大写开头：下面把它嵌进别的结构体，GORM 只会填导出的嵌入字段
type Sums struct {
	Requests int64           `json:"requests"`
	Tokens   int64           `json:"tokens"`
	Cost     decimal.Decimal `json:"cost"`
}

const sumCols = "COUNT(*) AS requests, COALESCE(SUM(total_tokens),0) AS tokens, COALESCE(SUM(cost),0) AS cost"

// overview 总览：今天、本月的合计，本月三家各占多少，最近 N 天每天每家用了多少。
func (a *Admin) overview(c *gin.Context) {
	days := min(max(atoi(c.Query("days"), 14), 1), 90)
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	db := a.db.WithContext(c.Request.Context()).Table("request_log")

	var out struct {
		Today      Sums `json:"today"`
		Month      Sums `json:"month"`
		ByProvider []struct {
			ProviderID uint64 `json:"provider_id"`
			Sums
		} `json:"by_provider"`
		Daily []struct {
			Day        string `json:"day"`
			ProviderID uint64 `json:"provider_id"`
			Sums
		} `json:"daily"`
	}
	err := errors.Join(
		db.Session(&gorm.Session{}).Select(sumCols).Where("created_at >= ?", today).Scan(&out.Today).Error,
		db.Session(&gorm.Session{}).Select(sumCols).Where("created_at >= ?", month).Scan(&out.Month).Error,
		db.Session(&gorm.Session{}).Select("provider_id, "+sumCols).Where("created_at >= ?", month).Group("provider_id").Scan(&out.ByProvider).Error,
		db.Session(&gorm.Session{}).Select("day_key AS day, provider_id, "+sumCols).Where("created_at >= ?", today.AddDate(0, 0, 1-days)).
			Group("day_key, provider_id").Order("day_key").Scan(&out.Daily).Error,
	)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, out)
}

// usage 每个用户在每家 API 上：配额多少、用了多少、占着多少，本月花了多少钱。
func (a *Admin) usage(c *gin.Context) {
	now := time.Now()
	db := a.db.WithContext(c.Request.Context())
	var rows []struct {
		UserID     uint64          `json:"user_id"`
		UserName   string          `json:"user_name"`
		AppName    string          `json:"app_name"`
		ProviderID uint64          `json:"provider_id"`
		Period     *string         `json:"period"`
		TokenLimit *int64          `json:"token_limit"` // 空 = 没有配额，不能用
		IsDefault  bool            `json:"is_default"`
		Used       int64           `json:"used"`
		Reserved   int64           `json:"reserved"`
		MonthCost  decimal.Decimal `json:"month_cost"`
		MonthReqs  int64           `json:"month_requests"`
	}
	// 用户 × 三家 API 全部列出来，没用过的也显示 0。
	// 配额先找单独设置的（q），没有用默认的（d）；用量取配额周期对应的那一行
	err := db.Raw(`
SELECT u.id AS user_id, u.name AS user_name, a.name AS app_name, p.id AS provider_id,
       COALESCE(q.period, d.period) AS period, COALESCE(q.token_limit, d.token_limit) AS token_limit, q.id IS NULL AS is_default,
       COALESCE(qu.used, 0) AS used, COALESCE(qu.reserved, 0) AS reserved,
       COALESCE(l.cost, 0) AS month_cost, COALESCE(l.reqs, 0) AS month_reqs
FROM app_user u
JOIN app a ON a.id = u.app_id
CROSS JOIN provider p
LEFT JOIN quota q ON q.user_id = u.id AND q.provider_id = p.id
LEFT JOIN quota d ON d.user_id = 0 AND d.provider_id = p.id
LEFT JOIN quota_usage qu ON qu.user_id = u.id AND qu.provider_id = p.id
     AND qu.period_key = IF(COALESCE(q.period, d.period) = 'day', ?, ?)
LEFT JOIN (SELECT user_id, provider_id, SUM(cost) AS cost, COUNT(*) AS reqs FROM request_log WHERE created_at >= ? GROUP BY user_id, provider_id) l
     ON l.user_id = u.id AND l.provider_id = p.id
ORDER BY u.id, p.id`, now.Format("2006-01-02"), now.Format("2006-01"),
		time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())).Scan(&rows).Error
	list(c, rows, err)
}

func (a *Admin) requests(c *gin.Context) {
	page, size := max(atoi(c.Query("page"), 1), 1), min(max(atoi(c.Query("size"), 20), 1), 100)
	db := a.db.WithContext(c.Request.Context()).Table("request_log l")
	for col, v := range map[string]string{"l.user_id": c.Query("user_id"), "l.provider_id": c.Query("provider_id"), "l.status": c.Query("status")} {
		if v != "" {
			db = db.Where(col+" = ?", v) // 列名是上面写死的，只有值来自请求
		}
	}
	var total int64
	var rows []struct {
		store.RequestLog
		UserName string `json:"user_name"`
		AppName  string `json:"app_name"`
	}
	err := db.Session(&gorm.Session{}).Count(&total).Error
	if err == nil {
		err = db.Session(&gorm.Session{}).Select("l.*, u.name AS user_name, a.name AS app_name").
			Joins("JOIN app_user u ON u.id = l.user_id").Joins("JOIN app a ON a.id = l.app_id").
			Order("l.id DESC").Limit(size).Offset((page - 1) * size).Scan(&rows).Error
	}
	if err != nil {
		oops(c, err)
		return
	}
	if rows == nil {
		c.JSON(200, gin.H{"list": []int{}, "total": total})
		return
	}
	c.JSON(200, gin.H{"list": rows, "total": total})
}

func (a *Admin) users(c *gin.Context) {
	var rows []struct {
		ID      uint64 `json:"id"`
		Name    string `json:"name"`
		AppName string `json:"app_name"`
	}
	err := a.db.WithContext(c.Request.Context()).Table("app_user u").Select("u.id, u.name, a.name AS app_name").
		Joins("JOIN app a ON a.id = u.app_id").Order("u.id").Scan(&rows).Error
	list(c, rows, err)
}

// ---------- 配额 ----------

func (a *Admin) quotas(c *gin.Context) {
	var rows []struct {
		store.Quota
		UserName *string `json:"user_name"` // 空 = 默认配额
		AppName  *string `json:"app_name"`
	}
	err := a.db.WithContext(c.Request.Context()).Table("quota q").Select("q.*, u.name AS user_name, a.name AS app_name").
		Joins("LEFT JOIN app_user u ON u.id = q.user_id").Joins("LEFT JOIN app a ON a.id = u.app_id").
		Order("q.user_id, q.provider_id").Scan(&rows).Error
	list(c, rows, err)
}

// saveQuota 新建或修改：同一个用户、同一家 API 只有一条，已经有就改它。
func (a *Admin) saveQuota(c *gin.Context) {
	var in struct {
		UserID     uint64 `json:"user_id"`
		ProviderID uint64 `json:"provider_id"`
		Period     string `json:"period"`
		TokenLimit *int64 `json:"token_limit"`
	}
	if !bind(c, &in) {
		return
	}
	if (in.Period != "day" && in.Period != "month") || in.TokenLimit == nil || *in.TokenLimit < 0 {
		bad(c, 400, "周期只能是按天或按月，上限不能是负数")
		return
	}
	db := a.db.WithContext(c.Request.Context())
	if in.UserID != 0 && !a.exists(c, &store.AppUser{}, in.UserID, "没有这个用户") {
		return
	}
	if !a.exists(c, &store.Provider{}, in.ProviderID, "没有这家 API") {
		return
	}
	q := store.Quota{UserID: in.UserID, ProviderID: in.ProviderID, Period: in.Period, TokenLimit: *in.TokenLimit, UpdatedAt: time.Now()}
	done(c, db.Clauses(clause.OnConflict{DoUpdates: clause.AssignmentColumns([]string{"period", "token_limit", "updated_at"})}).Create(&q).Error)
}

// deleteQuota 删掉单独设置的，这个人改用默认配额。默认配额不让删，不想给就改成 0。
func (a *Admin) deleteQuota(c *gin.Context) {
	res := a.db.WithContext(c.Request.Context()).Where("id = ? AND user_id <> 0", c.Param("id")).Delete(&store.Quota{})
	if res.Error == nil && res.RowsAffected == 0 {
		bad(c, 400, "默认配额不能删，不想给额度就改成 0")
		return
	}
	done(c, res.Error)
}

// ---------- 三家 API ----------

func (a *Admin) providers(c *gin.Context) {
	var ps []store.Provider
	if err := a.db.WithContext(c.Request.Context()).Order("id").Find(&ps).Error; err != nil {
		oops(c, err)
		return
	}
	out := []gin.H{}
	for _, p := range ps {
		out = append(out, gin.H{"id": p.ID, "name": p.Name, "kind": p.Kind, "base_url": p.BaseURL, "enabled": p.Enabled,
			"has_key": len(p.KeyCipher) > 0, "key_tail": p.KeyTail, "updated_at": p.UpdatedAt})
	}
	c.JSON(200, out)
}

func (a *Admin) updateProvider(c *gin.Context) {
	var in struct {
		BaseURL string `json:"base_url"`
		Enabled bool   `json:"enabled"`
	}
	if !bind(c, &in) {
		return
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		bad(c, 400, "地址要以 http:// 或 https:// 开头")
		return
	}
	var p store.Provider
	if !a.load(c, &p, c.Param("id"), "没有这家 API") {
		return
	}
	done(c, a.db.WithContext(c.Request.Context()).Model(&p).
		Updates(map[string]any{"base_url": strings.TrimRight(in.BaseURL, "/"), "enabled": in.Enabled, "updated_at": time.Now()}).Error)
}

func (a *Admin) setKey(c *gin.Context) {
	var in struct{ Key string }
	if !bind(c, &in) {
		return
	}
	in.Key = strings.TrimSpace(in.Key)
	if in.Key == "" || len(in.Key) > 400 || strings.ContainsAny(in.Key, " \r\n\t") {
		bad(c, 400, "密钥是空的，或者里面有空格、换行")
		return
	}
	var p store.Provider
	if !a.load(c, &p, c.Param("id"), "没有这家 API") {
		return
	}
	done(c, a.db.WithContext(c.Request.Context()).Model(&p).
		Updates(map[string]any{"key_cipher": a.box.Seal(in.Key), "key_tail": secret.Tail(in.Key), "updated_at": time.Now()}).Error)
}

func (a *Admin) testProvider(c *gin.Context) {
	var p store.Provider
	if !a.load(c, &p, c.Param("id"), "没有这家 API") {
		return
	}
	if len(p.KeyCipher) == 0 {
		bad(c, 400, "还没有填密钥")
		return
	}
	var m store.Model
	if err := a.db.WithContext(c.Request.Context()).Where("provider_id = ? AND enabled = 1", p.ID).Order("id").First(&m).Error; err != nil {
		bad(c, 400, p.Name+" 没有启用的模型，没法测试")
		return
	}
	d, err := a.proxy.Test(c.Request.Context(), p, m)
	if err != nil {
		c.JSON(200, gin.H{"ok": false, "model": m.Name, "message": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true, "model": m.Name, "ms": d.Milliseconds()})
}

// ---------- 模型 ----------

func (a *Admin) models(c *gin.Context) {
	ms := []store.Model{}
	err := a.db.WithContext(c.Request.Context()).Order("provider_id, id").Find(&ms).Error
	list(c, ms, err)
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,64}$`)

func (a *Admin) bindModel(c *gin.Context) (m store.Model, ok bool) {
	if !bind(c, &m) {
		return
	}
	if !modelRe.MatchString(m.Name) || !modelRe.MatchString(m.UpstreamName) {
		bad(c, 400, "模型名是 1～64 位字母、数字或 . _ : / -")
		return
	}
	if m.MaxOutput < 1 || m.MaxOutput > 1_000_000 {
		bad(c, 400, "输出上限要在 1～1000000 之间")
		return
	}
	if m.PriceHit.IsNegative() || m.PriceMiss.IsNegative() || m.PriceOut.IsNegative() || m.PeakMultiplier.LessThan(decimal.NewFromInt(1)) {
		bad(c, 400, "单价不能是负数，高峰倍数不能小于 1")
		return
	}
	return m, a.exists(c, &store.Provider{}, m.ProviderID, "没有这家 API")
}

func (a *Admin) createModel(c *gin.Context) {
	m, ok := a.bindModel(c)
	if !ok {
		return
	}
	m.ID = 0
	done(c, a.db.WithContext(c.Request.Context()).Create(&m).Error)
}

func (a *Admin) updateModel(c *gin.Context) {
	m, ok := a.bindModel(c)
	if !ok {
		return
	}
	var old store.Model
	if !a.load(c, &old, c.Param("id"), "没有这个模型") {
		return
	}
	m.ID = old.ID
	done(c, a.db.WithContext(c.Request.Context()).Save(&m).Error)
}

// ---------- 应用 ----------

func (a *Admin) apps(c *gin.Context) {
	as := []store.App{}
	err := a.db.WithContext(c.Request.Context()).Order("id").Find(&as).Error
	list(c, as, err)
}

// createApp 密钥只在这一次响应里出现，库里只有哈希，之后谁也查不出来。
func (a *Admin) createApp(c *gin.Context) {
	var in struct{ Name string }
	if !bind(c, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := len([]rune(in.Name)); n < 1 || n > 64 {
		bad(c, 400, "名字 1～64 个字")
		return
	}
	key := secret.NewAppKey()
	app := store.App{Name: in.Name, KeyHash: secret.Hash(key), KeyTail: secret.Tail(key), Enabled: true, CreatedAt: time.Now()}
	if err := a.db.WithContext(c.Request.Context()).Create(&app).Error; err != nil {
		done(c, err)
		return
	}
	c.JSON(200, gin.H{"id": app.ID, "name": app.Name, "key": key})
}

func (a *Admin) updateApp(c *gin.Context) {
	var in struct{ Enabled bool }
	if !bind(c, &in) {
		return
	}
	var app store.App
	if !a.load(c, &app, c.Param("id"), "没有这个应用") {
		return
	}
	done(c, a.db.WithContext(c.Request.Context()).Model(&app).Update("enabled", in.Enabled).Error)
}

// ---------- 小工具 ----------

func bind(c *gin.Context, v any) bool {
	if err := c.ShouldBindJSON(v); err != nil {
		bad(c, 400, "请求格式不对")
		return false
	}
	return true
}

func bad(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

func oops(c *gin.Context, err error) {
	slog.Error("管理接口出错", "path", c.FullPath(), "err", err)
	bad(c, 500, "网关内部错误，看一下日志")
}

func done(c *gin.Context, err error) {
	var me *mysql.MySQLError
	switch {
	case err == nil:
		c.JSON(200, gin.H{"ok": true})
	case errors.As(err, &me) && me.Number == 1062:
		bad(c, 409, "这个名字已经有了")
	default:
		oops(c, err)
	}
}

// list 返回列表，空的时候是 [] 不是 null，页面不用特判。
func list[T any](c *gin.Context, rows []T, err error) {
	if err != nil {
		oops(c, err)
		return
	}
	if rows == nil {
		rows = []T{}
	}
	c.JSON(200, rows)
}

func (a *Admin) load(c *gin.Context, v any, id any, notFound string) bool {
	err := a.db.WithContext(c.Request.Context()).Where("id = ?", id).Take(v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		bad(c, 404, notFound)
		return false
	}
	if err != nil {
		oops(c, err)
		return false
	}
	return true
}

func (a *Admin) exists(c *gin.Context, v any, id uint64, notFound string) bool {
	return a.load(c, v, id, notFound)
}

func atoi(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}
