// 三个对比实验，用假的大模型，不花钱。要先 docker compose up -d mysql。
//
//	go run ./cmd/quotademo quota   A 50 个请求同时来、额度只够 10 个：先查后扣 vs 预扣
//	go run ./cmd/quotademo crash   B 回答到一半强行杀掉网关，占住的额度能不能还回来
//	go run ./cmd/quotademo latency C 直连大模型 vs 经过网关，首字慢多少
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"ai-gateway/internal/mockllm"
	"ai-gateway/internal/quota"
	"ai-gateway/internal/store"
	"ai-gateway/internal/testdb"
)

const dbName = "ai_gateway_demo" // 单独的库，每次重建

func main() {
	if len(os.Args) != 2 {
		log.Fatal("用法：go run ./cmd/quotademo quota|crash|latency")
	}
	slog.SetLogLoggerLevel(slog.LevelError) // 不打慢查询日志，只看结果
	db, err := testdb.Open(dbName)
	if err != nil {
		log.Fatal("连不上 MySQL：", err)
	}
	switch os.Args[1] {
	case "quota":
		quotaDemo(db)
	case "crash":
		crashDemo(db)
	case "latency":
		latencyDemo(db)
	default:
		log.Fatal("没有这个实验")
	}
}

// ---------- A ----------

func quotaDemo(db *gorm.DB) {
	const n, each, limit, rounds = 50, 1000, 10_000, 10
	fmt.Printf("每次用 %d token，额度 %d（够 10 次），%d 个请求同时来，各跑 %d 轮\n\n", each, limit, n, rounds)
	must(db.Exec("UPDATE quota SET token_limit = ?", limit).Error)
	q := quota.New(db)
	ctx := context.Background()
	call := func() { time.Sleep(200 * time.Millisecond) } // 假装在等大模型回答

	run := func(name string, one func(user uint64) bool) {
		over, worst, total := 0, int64(0), int64(0)
		for r := range rounds {
			user := uint64(time.Now().UnixNano()) + uint64(r) // 每轮换一个新用户
			var pass atomic.Int64
			var wg sync.WaitGroup
			for range n {
				wg.Go(func() {
					if one(user) {
						pass.Add(1)
					}
				})
			}
			wg.Wait()
			total += pass.Load()
			worst = max(worst, pass.Load())
			if pass.Load()*each > limit {
				over++
			}
		}
		fmt.Printf("%s：用超 %d/%d 轮，平均放行 %.1f 个，最多一轮用掉 %d token\n", name, over, rounds, float64(total)/rounds, worst*each)
	}

	month := time.Now().Format("2006-01")
	run("改前 先查余额、用完再扣", func(user uint64) bool {
		var used int64
		must(db.Raw("SELECT COALESCE(SUM(used),0) FROM quota_usage WHERE user_id = ? AND provider_id = 1 AND period_key = ?", user, month).Scan(&used).Error)
		if used+each > limit {
			return false
		}
		call()
		must(db.Exec("INSERT INTO quota_usage (user_id, provider_id, period_key, used) VALUES (?, 1, ?, ?) ON DUPLICATE KEY UPDATE used = used + VALUES(used)", user, month, each).Error)
		return true
	})
	run("改后 先预扣、再结算    ", func(user uint64) bool {
		rec := &store.RequestLog{RequestID: "demo", AppID: 1, UserID: user, ProviderID: 1, ModelName: "demo", ReservedTokens: each}
		if err := q.Reserve(ctx, rec); errors.Is(err, quota.ErrExceeded) {
			return false
		} else {
			must(err)
		}
		call()
		must(q.Settle(ctx, rec.ID, quota.Result{Status: quota.OK, Usage: quota.Usage{Completion: each}}))
		return true
	})
}

// ---------- 起一个真的网关进程，B 和 C 用 ----------

type gateway struct {
	cmd      *exec.Cmd
	url, key string
	bin      string
	port     int
}

func newGateway(upstream string) *gateway {
	dir, err := os.MkdirTemp("", "gwdemo")
	must(err)
	g := &gateway{bin: filepath.Join(dir, "gateway")}
	if runtime.GOOS == "windows" {
		g.bin += ".exe"
	}
	out, err := exec.Command("go", "build", "-o", g.bin, "./cmd/gateway").CombinedOutput()
	if err != nil {
		log.Fatal("要在 ai-gateway 目录下运行：", string(out))
	}
	l, err := net.Listen("tcp", "127.0.0.1:0") // 找一个没人用的端口
	must(err)
	g.port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	g.url = fmt.Sprintf("http://127.0.0.1:%d", g.port)
	g.start()

	token := g.api("", "POST", "/api/login", map[string]any{"username": "admin", "password": "demo"})["token"].(string)
	g.key = g.api(token, "POST", "/api/apps", map[string]any{"name": "demo"})["key"].(string)
	g.api(token, "PUT", "/api/providers/1", map[string]any{"base_url": upstream, "enabled": true})
	g.api(token, "PUT", "/api/providers/1/key", map[string]any{"key": "sk-demo-key-000"})
	return g
}

func (g *gateway) start() {
	g.cmd = exec.Command(g.bin)
	g.cmd.Env = append(os.Environ(), fmt.Sprintf("ADDR=127.0.0.1:%d", g.port), "MYSQL_DSN="+testdb.DSN(dbName),
		"ADMIN_USER=admin", "ADMIN_PASSWORD=demo", "JWT_SECRET=demo-secret-demo-secret", "CALL_TIMEOUT=4s", "STALE_AFTER=6s",
		"MASTER_KEY="+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	must(g.cmd.Start())
	for range 100 {
		if resp, err := http.Get(g.url + "/healthz"); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	log.Fatal("网关没起来")
}

func (g *gateway) kill() { _ = g.cmd.Process.Kill(); _ = g.cmd.Wait() }

func (g *gateway) api(token, method, path string, in any) map[string]any {
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest(method, g.url+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	must(err)
	defer resp.Body.Close()
	var out map[string]any
	must(json.NewDecoder(resp.Body).Decode(&out))
	if resp.StatusCode != 200 {
		log.Fatal(path, out)
	}
	return out
}

func chat(client *http.Client, url, key, user string) (*http.Response, error) {
	req, _ := http.NewRequest("POST", url+"/chat/completions", strings.NewReader(`{"model":"deepseek-flash","stream":true,"messages":[{"role":"user","content":"你好"}]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Gateway-User", user)
	resp, err := client.Do(req)
	if err == nil && resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		err = fmt.Errorf("%d %s", resp.StatusCode, b)
	}
	return resp, err
}

// ---------- B ----------

func crashDemo(db *gorm.DB) {
	up := httptest.NewServer(&mockllm.Server{Tokens: 1000, Delay: 10 * time.Millisecond})
	defer up.Close()
	g := newGateway(up.URL)
	defer func() { g.kill() }()
	show := func(when string) {
		var r struct{ Used, Reserved int64 }
		var status string
		must(db.Raw("SELECT used, reserved FROM quota_usage WHERE period_key = ?", time.Now().Format("2006-01")).Scan(&r).Error)
		must(db.Raw("SELECT status FROM request_log ORDER BY id DESC LIMIT 1").Scan(&status).Error)
		fmt.Printf("%-16s 已用 %d，占着 %d，明细状态 %s\n", when, r.Used, r.Reserved, status)
	}
	resp, err := chat(http.DefaultClient, g.url+"/v1", g.key, "zhangsan")
	must(err)
	_, _ = io.ReadFull(resp.Body, make([]byte, 1000))
	show("回答到一半")
	g.kill()
	resp.Body.Close()
	show("强行杀掉网关")
	g.start()
	show("刚重启")
	start := time.Now()
	for {
		var n int64
		must(db.Table("request_log").Where("status = 'pending'").Count(&n).Error)
		if n == 0 {
			break
		}
		if time.Since(start) > 30*time.Second {
			log.Fatal("30 秒还没释放")
		}
		time.Sleep(100 * time.Millisecond)
	}
	show("超时释放后")
	fmt.Println("\n实验里超时设成 6 秒，正式环境默认 15 分钟（要比一次调用的最长时间 10 分钟长）")
}

// ---------- C ----------

func latencyDemo(db *gorm.DB) {
	up := httptest.NewServer(&mockllm.Server{Tokens: 5, Delay: 2 * time.Millisecond})
	defer up.Close()
	g := newGateway(up.URL)
	defer g.kill()
	must(db.Exec("UPDATE quota SET token_limit = 1000000000000").Error)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 100}}

	measure := func(url, key string, workers, total int, sameUser bool) (p50, p95 time.Duration) {
		var mu sync.Mutex
		var all []time.Duration
		var wg sync.WaitGroup
		for i := range workers {
			user := "zhangsan"
			if !sameUser {
				user = fmt.Sprintf("user%d", i)
			}
			wg.Go(func() {
				for range total / workers {
					t := time.Now()
					resp, err := chat(client, url, key, user)
					must(err)
					_, err = resp.Body.Read(make([]byte, 1)) // 读到第一个字节
					must(err)
					d := time.Since(t)
					_, _ = io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					mu.Lock()
					all = append(all, d)
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		slices.Sort(all)
		return all[len(all)/2], all[len(all)*95/100]
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	measure(up.URL, "x", 1, 20, true) // 预热
	measure(g.url+"/v1", g.key, 50, 100, false)
	fmt.Println("首字耗时（毫秒），假的大模型约 2ms 后吐第一个字")
	for _, c := range []struct {
		name    string
		workers int
		same    bool
	}{{"1 个请求", 1, true}, {"50 个人同时", 50, false}, {"同一个人 50 个", 50, true}} {
		a50, a95 := measure(up.URL, "x", c.workers, 1000, c.same)
		b50, b95 := measure(g.url+"/v1", g.key, c.workers, 1000, c.same)
		fmt.Printf("%s：直连 p50 %.1f p95 %.1f | 经过网关 p50 %.1f p95 %.1f | 多了 p50 %.1f p95 %.1f\n",
			c.name, ms(a50), ms(a95), ms(b50), ms(b95), ms(b50-a50), ms(b95-a95))
	}
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
