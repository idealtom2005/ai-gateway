// Package testdb 给测试和对比实验准备一个干净的库：删掉重建，再执行 migrations/001_init.sql。
// 用单独的库名，不会碰到网关正在用的 ai_gateway。
package testdb

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"gorm.io/gorm"

	"ai-gateway/internal/store"
)

func Open(name string) (*gorm.DB, error) {
	addr := os.Getenv("TEST_MYSQL_ADDR")
	if addr == "" {
		addr = "127.0.0.1:3308"
	}
	dsn := func(db string) string {
		return fmt.Sprintf("root:root@tcp(%s)/%s?charset=utf8mb4&parseTime=True&loc=Local&interpolateParams=true&multiStatements=true", addr, db)
	}
	root, err := store.Open(dsn(""))
	if err != nil {
		return nil, err
	}
	if err := root.Exec("DROP DATABASE IF EXISTS " + name + "; CREATE DATABASE " + name).Error; err != nil {
		return nil, err
	}
	if r, err := root.DB(); err == nil {
		_ = r.Close()
	}
	_, file, _, _ := runtime.Caller(0)
	sql, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "migrations", "001_init.sql"))
	if err != nil {
		return nil, err
	}
	db, err := store.Open(dsn(name))
	if err != nil {
		return nil, err
	}
	return db, db.Exec(string(sql)).Error
}

// DSN 给需要另起网关进程的实验用。
func DSN(name string) string {
	return "root:root@tcp(127.0.0.1:3308)/" + name + "?charset=utf8mb4&parseTime=True&loc=Local&interpolateParams=true"
}
