// Package store 是数据库里的表和几个到处要用的查询。表结构以 migrations/*.sql 为准。
package store

import (
	"errors"
	"log/slog"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

type App struct {
	ID        uint64    `json:"id"`
	Name      string    `json:"name"`
	KeyHash   string    `json:"-"`
	KeyTail   string    `json:"key_tail"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

type AppUser struct {
	ID        uint64    `json:"id"`
	AppID     uint64    `json:"app_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Provider struct {
	ID        uint64    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	BaseURL   string    `json:"base_url"`
	KeyCipher []byte    `json:"-"` // 密文也不往外给
	KeyTail   string    `json:"key_tail"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Model struct {
	ID             uint64          `json:"id"`
	Name           string          `json:"name"`
	ProviderID     uint64          `json:"provider_id"`
	UpstreamName   string          `json:"upstream_name"`
	MaxOutput      int64           `json:"max_output"`
	PriceHit       decimal.Decimal `json:"price_hit"`
	PriceMiss      decimal.Decimal `json:"price_miss"`
	PriceOut       decimal.Decimal `json:"price_out"`
	PeakMultiplier decimal.Decimal `json:"peak_multiplier"`
	Enabled        bool            `json:"enabled"`
}

type Quota struct {
	ID         uint64    `json:"id"`
	UserID     uint64    `json:"user_id"` // 0 = 默认配额
	ProviderID uint64    `json:"provider_id"`
	Period     string    `json:"period"` // day / month
	TokenLimit int64     `json:"token_limit"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type RequestLog struct {
	ID               uint64          `json:"id"`
	RequestID        string          `json:"request_id"`
	AppID            uint64          `json:"app_id"`
	UserID           uint64          `json:"user_id"`
	ProviderID       uint64          `json:"provider_id"`
	ModelName        string          `json:"model_name"`
	Stream           bool            `json:"stream"`
	Status           string          `json:"status"`
	ReservedTokens   int64           `json:"reserved_tokens"`
	DayKey           string          `json:"-"`
	MonthKey         string          `json:"-"`
	PromptTokens     int64           `json:"prompt_tokens"`
	CachedTokens     int64           `json:"cached_tokens"`
	CompletionTokens int64           `json:"completion_tokens"`
	ReasoningTokens  int64           `json:"reasoning_tokens"`
	TotalTokens      int64           `json:"total_tokens"`
	Estimated        bool            `json:"estimated"`
	Cost             decimal.Decimal `json:"cost"`
	FirstTokenMs     int64           `json:"first_token_ms"`
	DurationMs       int64           `json:"duration_ms"`
	Error            string          `json:"error"`
	CreatedAt        time.Time       `json:"created_at"`
}

func Open(dsn string) (*gorm.DB, error) {
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true}, // 结构体 AppUser 对应表 app_user
		Logger: logger.NewSlogLogger(slog.Default(), logger.Config{
			SlowThreshold: 200 * time.Millisecond, LogLevel: logger.Warn,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true, // SQL 日志不打参数，里面可能有密钥哈希
		}),
	})
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(50)
	sqlDB.SetMaxIdleConns(50)
	sqlDB.SetConnMaxLifetime(time.Hour)
	return db, nil
}

// EnsureUser 找到这个用户，第一次见到就登记。两个请求同时第一次来，唯一索引保证只插进一行，后到的再查一遍。
func EnsureUser(db *gorm.DB, appID uint64, name string) (AppUser, error) {
	var u AppUser
	err := db.Where("app_id = ? AND name = ?", appID, name).Take(&u).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return u, err
	}
	row := AppUser{AppID: appID, Name: name, CreatedAt: time.Now()}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return u, err
	}
	err = db.Where("app_id = ? AND name = ?", appID, name).Take(&u).Error
	return u, err
}
