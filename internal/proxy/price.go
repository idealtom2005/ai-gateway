package proxy

import (
	"time"

	"github.com/shopspring/decimal"

	"ai-gateway/internal/quota"
	"ai-gateway/internal/store"
)

var (
	million = decimal.NewFromInt(1_000_000)
	beijing = time.FixedZone("CST", 8*3600)
)

// cost 按模型单价估算金额（元）。只用来展示，配额不看它。
func cost(m store.Model, u quota.Usage, at time.Time) decimal.Decimal {
	sum := m.PriceHit.Mul(decimal.NewFromInt(u.Cached)).
		Add(m.PriceMiss.Mul(decimal.NewFromInt(u.Prompt - u.Cached))).
		Add(m.PriceOut.Mul(decimal.NewFromInt(u.Completion)))
	if isPeak(at) {
		sum = sum.Mul(m.PeakMultiplier)
	}
	return sum.Div(million).Round(6)
}

// isPeak DeepSeek 的高峰时段：北京时间周一到周五 9:00–12:00、14:00–18:00。法定节假日没有处理，会算贵一点。
func isPeak(t time.Time) bool {
	t = t.In(beijing)
	if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	h := t.Hour()
	return (h >= 9 && h < 12) || (h >= 14 && h < 18)
}
