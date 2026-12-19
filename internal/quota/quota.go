// Package quota 管额度：调用前预扣（Reserve），拿到真实用量后结算（Settle），没人结算的定时释放（Sweep）。
package quota

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"ai-gateway/internal/store"
)

var (
	ErrExceeded = errors.New("额度不够")
	ErrNoQuota  = errors.New("没有配额")
)

// 请求明细的状态
const (
	Pending  = "pending"  // 进行中，额度还占着
	OK       = "ok"       // 正常结束
	Failed   = "failed"   // 上游报错，没有用量
	Canceled = "canceled" // 用户中途断开，或上游中途断了，用量是估算的
	Expired  = "expired"  // 网关崩溃留下的，超时释放
)

type Service struct {
	db  *gorm.DB
	now func() time.Time // 测试时换成假的时间
}

func New(db *gorm.DB) *Service { return &Service{db: db, now: time.Now} }

// Usage 是一次调用的真实（或估算的）用量。
type Usage struct {
	Prompt, Cached, Completion, Reasoning int64
}

// Total 算进配额的 token。思考过程已经包含在 Completion 里，命中缓存的已经包含在 Prompt 里，不重复加。
func (u Usage) Total() int64 { return u.Prompt + u.Completion }

// Result 是结算时要记下来的东西。
type Result struct {
	Status       string
	Usage        Usage
	Estimated    bool
	Cost         decimal.Decimal
	FirstTokenMs int64
	DurationMs   int64
	Error        string
}

// Limit 查一个用户在一家 API 上的配额：单独设置的优先，没有就用默认的（user_id = 0）。
func (s *Service) Limit(ctx context.Context, userID, providerID uint64) (store.Quota, error) {
	var q store.Quota
	err := s.db.WithContext(ctx).Where("provider_id = ? AND user_id IN (0, ?)", providerID, userID).
		Order("user_id DESC").First(&q).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return q, ErrNoQuota
	}
	return q, err
}

// Reserve 预扣：先把 rec.ReservedTokens 占住，再去调上游。返回明细的 id，结算时用。
//
// 关键是"检查"和"占住"在同一条 UPDATE 里完成。分成先 SELECT 再 UPDATE 的话，
// 同时来的 10 个请求会都看到"还有额度"，然后一起用超。
func (s *Service) Reserve(ctx context.Context, rec *store.RequestLog) error {
	q, err := s.Limit(ctx, rec.UserID, rec.ProviderID)
	if err != nil {
		return err
	}
	now := s.now()
	rec.DayKey, rec.MonthKey = now.Format("2006-01-02"), now.Format("2006-01")
	rec.Status, rec.CreatedAt = Pending, now
	if err := s.ensureRows(ctx, rec); err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 明细和额度在同一个事务里：占了额度就一定有记录，崩溃后才知道要还多少。
		// 先写明细、后改额度：额度那两行是同一个人的所有请求都要抢的，越晚锁、锁得越短
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		// 今天、本月两行都记，只有配额选的那个周期才检查上限。
		// 固定先更新"天"再更新"月"：所有事务加锁顺序一样，不会互相等（死锁）
		for _, p := range []struct{ period, key string }{{"day", rec.DayKey}, {"month", rec.MonthKey}} {
			sql := "UPDATE quota_usage SET reserved = reserved + ? WHERE user_id = ? AND provider_id = ? AND period_key = ?"
			args := []any{rec.ReservedTokens, rec.UserID, rec.ProviderID, p.key}
			if p.period == q.Period {
				sql += " AND used + reserved + ? <= ?"
				args = append(args, rec.ReservedTokens, q.TokenLimit)
			}
			res := tx.Exec(sql, args...)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrExceeded // 返回错误，事务回滚，明细和前面占的都撤掉
			}
		}
		return nil
	})
	return err
}

// ensureRows 保证今天、本月的两行存在。放在事务外面：
// 并发时 INSERT IGNORE 撞上已有的行会给它加共享锁，接着在同一事务里 UPDATE 就容易死锁。
func (s *Service) ensureRows(ctx context.Context, rec *store.RequestLog) error {
	db := s.db.WithContext(ctx)
	var n int64
	if err := db.Table("quota_usage").Where("user_id = ? AND provider_id = ? AND period_key IN ?",
		rec.UserID, rec.ProviderID, []string{rec.DayKey, rec.MonthKey}).Count(&n).Error; err != nil || n == 2 {
		return err
	}
	for _, key := range []string{rec.DayKey, rec.MonthKey} {
		if err := db.Exec("INSERT IGNORE INTO quota_usage (user_id, provider_id, period_key) VALUES (?, ?, ?)",
			rec.UserID, rec.ProviderID, key).Error; err != nil {
			return err
		}
	}
	return nil
}

// Settle 结算：放掉占住的，记上真实用量。重复调用没有副作用，因为只有 pending 的明细能被改，改成功的那一次才动额度。
func (s *Service) Settle(ctx context.Context, id uint64, r Result) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rec store.RequestLog
		if err := tx.Select("id, user_id, provider_id, reserved_tokens, day_key, month_key").Take(&rec, id).Error; err != nil {
			return err
		}
		res := tx.Table("request_log").Where("id = ? AND status = ?", id, Pending).Updates(map[string]any{
			"status": r.Status, "prompt_tokens": r.Usage.Prompt, "cached_tokens": r.Usage.Cached,
			"completion_tokens": r.Usage.Completion, "reasoning_tokens": r.Usage.Reasoning,
			"total_tokens": r.Usage.Total(), "estimated": r.Estimated, "cost": r.Cost,
			"first_token_ms": r.FirstTokenMs, "duration_ms": r.DurationMs, "error": truncate(r.Error, 500),
		})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error // 0 行：已经结算过或释放过了
		}
		for _, key := range []string{rec.DayKey, rec.MonthKey} {
			res := tx.Exec("UPDATE quota_usage SET reserved = reserved - ?, used = used + ? WHERE user_id = ? AND provider_id = ? AND period_key = ?",
				rec.ReservedTokens, r.Usage.Total(), rec.UserID, rec.ProviderID, key)
			if res.Error != nil {
				return res.Error
			}
		}
		return nil
	})
}

// Sweep 释放超过 staleAfter 还没结算的预扣（网关崩溃或被强行停掉时留下的）。返回释放了几条。
// 这些请求用了多少已经无从知道，按 0 算：宁可少算，不冤枉用户。
func (s *Service) Sweep(ctx context.Context, staleAfter time.Duration) (int, error) {
	var ids []uint64
	if err := s.db.WithContext(ctx).Table("request_log").
		Where("status = ? AND created_at < ?", Pending, s.now().Add(-staleAfter)).
		Limit(500).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	for i, id := range ids {
		if err := s.Settle(ctx, id, Result{Status: Expired, Error: "网关中途退出，没有结算，超时释放"}); err != nil {
			return i, fmt.Errorf("释放 %d: %w", id, err)
		}
	}
	return len(ids), nil
}

// RunSweeper 启动时先释放一次，之后定时跑，直到 ctx 结束。
func (s *Service) RunSweeper(ctx context.Context, staleAfter time.Duration) {
	t := time.NewTicker(min(staleAfter/3, time.Minute))
	defer t.Stop()
	for {
		if n, err := s.Sweep(ctx, staleAfter); err != nil && ctx.Err() == nil {
			slog.Error("释放超时预扣失败", "err", err)
		} else if n > 0 {
			slog.Warn("释放了没结算的预扣", "count", n)
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
