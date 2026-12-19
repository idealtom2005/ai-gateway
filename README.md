# AI 网关

公司里的应用不直接调大模型，统一走这个网关。它替应用保管 API 密钥，按用户统计 token，并给每个用户在每家 API 上设配额，用完就不能再用。

支持 DeepSeek、Kimi、MiniMax。接口是 OpenAI 格式，应用改一下地址和密钥就能接入。

![一次请求怎么走](docs/images/arch.svg)

## 页面

总览（截图里是假模型跑出来的演示数据）：

![总览](docs/images/overview.png)

每个用户在三家各用了多少、还剩多少：

![用户用量](docs/images/usage.png)

另外还有请求明细、配额、模型、API 密钥、应用这几页。

## 启动

需要 Docker 和 Go。

```bash
go run ./cmd/gateway -init-env
docker compose up -d --build
```

第一条生成 `.env`，里面是随机的管理员密码和主密钥。然后打开 http://localhost:8001 ，用 `.env` 里的账号密码登录：

1. "API 密钥"页填密钥，点"测试"
2. "应用"页新建应用，拿到应用密钥
3. 应用这样调用：

```bash
curl http://localhost:8090/v1/chat/completions \
  -H "Authorization: Bearer <应用密钥>" \
  -H "X-Gateway-User: zhangsan" \
  -H "Content-Type: application/json" \
  -d '{"model":"deepseek-flash","stream":true,"messages":[{"role":"user","content":"hello"}]}'
```

没有密钥也能试：`docker compose --profile mock up -d` 会多起一个假的大模型，把某一家的地址改成 `http://mockllm:8091`，密钥随便填。

## 几个关键做法

**不会用超。** 调用前先按"估算的输入 + 输出上限"占住额度，拿到真实用量再多退少补。检查和占用在同一条 `UPDATE ... WHERE used + reserved + ? <= 上限` 里完成，所以并发请求不会同时看到"还有额度"。代码在 `internal/quota/quota.go`。

**异常时账也对得上。**

| 情况 | 怎么处理 |
|---|---|
| 用户中途关掉页面 | 取消上游请求，按已收到的内容估算用量，明细里标"估算" |
| 上游中途断开 | 掐断和应用的连接，应用不会把半句话当成完整回答 |
| 上游报错 | 不算用量，占住的额度全部退回 |
| 网关崩溃 | 重启后把超时没结算的额度释放掉 |

**三家的差异收在一个文件里。** 参数名、用量字段、MiniMax 放在响应体里的错误码，都在 `internal/proxy/dialect.go`。另外 MiniMax 的流式回答结束时不发 `[DONE]`，网关会替它补上，应用看到的三家是一样的。

**密钥。** 上游密钥用 AES-256-GCM 加密后入库，主密钥只在环境变量里。应用密钥只存 SHA-256 哈希，创建时显示一次。

## 对比实验

用假的大模型，本机（Windows，MySQL 在 Docker Desktop 里）跑的。

| 实验 | 命令 | 结果 |
|---|---|---|
| 50 个请求同时来，额度够 10 个，跑 10 轮 | `go run ./cmd/quotademo quota` | 先查后扣：10 轮都用超，每轮放行 50 个。预扣：一次没超，每轮正好 10 个 |
| 回答到一半强行杀掉网关 | `go run ./cmd/quotademo crash` | 占住的 8224 token 在重启后超时释放 |
| 首字比直连慢多少（中位数） | `go run ./cmd/quotademo latency` | 单个请求约 16 ms；50 个人同时约 78 ms；同一个人 50 个并发约 173 ms |

同一个人并发时更慢，是因为这些请求要排队改同一行配额。

## 测试

```bash
docker compose up -d mysql
go test -p 1 ./...
```

用真的 MySQL（单独的测试库）和假的大模型，覆盖三家的流式和非流式、50 并发抢额度、中途断开、上游各种报错、超时释放和重复结算。

## 已知的限制

- 金额是估算：DeepSeek 的高峰价没有排除法定节假日，Kimi 写缓存的费用没有单独算。
- 额度快用完时会提前一点被拒，因为预扣按输出上限算。
- 没有限流，也没有一家出故障自动换另一家。
- 本机用的是 HTTP，端口只对本机开放。放到公网要先加 HTTPS。
