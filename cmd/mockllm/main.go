// 假的大模型，端口 8091。在网关的"API 密钥"页面把某一家的地址改成它，不花钱就能试整个流程。
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"ai-gateway/internal/mockllm"
)

func main() {
	addr := flag.String("addr", ":8091", "监听地址")
	tokens := flag.Int("tokens", 50, "每次生成多少 token")
	delay := flag.Duration("delay", 30*time.Millisecond, "每个 token 隔多久")
	flag.Parse()
	log.Println("假的大模型在", *addr)
	log.Fatal(http.ListenAndServe(*addr, &mockllm.Server{Tokens: *tokens, Delay: *delay}))
}
