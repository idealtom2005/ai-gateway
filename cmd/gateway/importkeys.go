package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"ai-gateway/internal/config"
	"ai-gateway/internal/secret"
	"ai-gateway/internal/store"
)

// keyVars .env 里的名字 → provider.kind
var keyVars = map[string]string{"DEEPSEEK_API_KEY": "deepseek", "KIMI_API_KEY": "kimi", "MINIMAX_API_KEY": "minimax"}

// importKeys 把 .env 里填的上游密钥加密存进库，存好后把 .env 里的原文清空，不留明文。
// 和在"API 密钥"页面上填是一样的效果。
func importKeys(path string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	box, err := secret.NewBox(cfg.MasterKey)
	if err != nil {
		return err
	}
	db, err := store.Open(cfg.DSN)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines, n := strings.Split(string(raw), "\n"), 0
	for i, line := range lines {
		name, key, _ := strings.Cut(strings.TrimSpace(line), "=")
		kind := keyVars[name]
		key = strings.Trim(strings.TrimSpace(key), `"'`)
		if kind == "" || key == "" {
			continue
		}
		if strings.ContainsAny(key, " \t") || len(key) > 400 {
			return fmt.Errorf("%s 里有空格或太长，检查一下", name)
		}
		res := db.Model(&store.Provider{}).Where("kind = ?", kind).
			Updates(map[string]any{"key_cipher": box.Seal(key), "key_tail": secret.Tail(key), "updated_at": time.Now()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("库里没有 %s", kind)
		}
		lines[i] = name + "="
		n++
		fmt.Printf("%s 已加密保存，末 4 位 %s\n", name, secret.Tail(key))
	}
	if n == 0 {
		return errors.New(".env 里三个密钥都是空的，先填再运行（填完记得保存文件）")
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600)
}
