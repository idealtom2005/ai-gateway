// Package server 把各个部分组装成一个 HTTP 服务。
package server

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"ai-gateway/internal/admin"
	"ai-gateway/internal/config"
	"ai-gateway/internal/proxy"
	"ai-gateway/internal/quota"
	"ai-gateway/internal/secret"
)

func New(db *gorm.DB, cfg *config.Config, q *quota.Service) (*gin.Engine, error) {
	box, err := secret.NewBox(cfg.MasterKey)
	if err != nil {
		return nil, err
	}
	p := proxy.New(db, q, box, cfg.CallTimeout)

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/healthz", func(c *gin.Context) {
		sqlDB, err := db.DB()
		if err != nil || sqlDB.PingContext(c.Request.Context()) != nil {
			c.String(503, "db down")
			return
		}
		c.String(200, "ok")
	})

	// 给应用用的：应用密钥认证，OpenAI 格式
	v1 := r.Group("/v1", p.Auth)
	v1.GET("/models", p.Models)
	v1.POST("/chat/completions", p.Chat)

	// 给管理页面用的：管理员登录
	admin.New(db, cfg, box, p).Routes(r.Group("/api"))
	return r, nil
}
