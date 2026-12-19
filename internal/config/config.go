// Package config 读配置。全部来自环境变量；本机开发时先读当前目录的 .env（真正的环境变量优先）。
package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

type Config struct {
	Addr          string
	DSN           string
	AdminUser     string
	AdminPassword string
	JWTSecret     []byte
	MasterKey     []byte        // 32 字节，加密上游 API 密钥
	CallTimeout   time.Duration // 一次上游调用最长多久
	StaleAfter    time.Duration // 预扣多久还没结算就当作网关崩溃留下的，释放掉。必须比 CallTimeout 长
}

func Load() (*Config, error) {
	loadDotEnv(".env")
	c := &Config{
		Addr:          env("ADDR", ":8090"),
		DSN:           env("MYSQL_DSN", "root:root@tcp(127.0.0.1:3308)/ai_gateway?charset=utf8mb4&parseTime=True&loc=Local&interpolateParams=true"),
		AdminUser:     env("ADMIN_USER", "admin"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		JWTSecret:     []byte(os.Getenv("JWT_SECRET")),
	}
	var errs []error
	if c.AdminPassword == "" {
		errs = append(errs, errors.New("ADMIN_PASSWORD 为空"))
	}
	if len(c.JWTSecret) < 16 {
		errs = append(errs, errors.New("JWT_SECRET 至少 16 个字符"))
	}
	var err error
	if c.MasterKey, err = base64.StdEncoding.DecodeString(os.Getenv("MASTER_KEY")); err != nil || len(c.MasterKey) != 32 {
		errs = append(errs, errors.New("MASTER_KEY 要是 32 字节的 base64"))
	}
	if c.CallTimeout, err = time.ParseDuration(env("CALL_TIMEOUT", "10m")); err != nil {
		errs = append(errs, fmt.Errorf("CALL_TIMEOUT: %w", err))
	}
	if c.StaleAfter, err = time.ParseDuration(env("STALE_AFTER", "15m")); err != nil {
		errs = append(errs, fmt.Errorf("STALE_AFTER: %w", err))
	}
	if c.StaleAfter <= c.CallTimeout {
		errs = append(errs, errors.New("STALE_AFTER 必须比 CALL_TIMEOUT 长，否则会释放还在进行的请求"))
	}
	return c, errors.Join(errs...)
}

// InitEnv 生成一份随机值的 .env；已经有了就不动，免得换掉主密钥后旧的 API 密钥解不开。
func InitEnv(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "ADMIN_USER=admin\nADMIN_PASSWORD=%s\nJWT_SECRET=%s\nMASTER_KEY=%s\n",
		base64.RawURLEncoding.EncodeToString(random(12)), base64.RawURLEncoding.EncodeToString(random(32)), base64.StdEncoding.EncodeToString(random(32)))
	return err
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand 的 Read 不会返回错误
	return b
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func loadDotEnv(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for line := range strings.Lines(string(b)) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && !strings.HasPrefix(k, "#") && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}
