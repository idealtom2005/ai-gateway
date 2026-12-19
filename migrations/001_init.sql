-- AI 网关的 7 张表。MySQL 容器第一次启动（数据卷是空的）时自动执行。
SET NAMES utf8mb4;

-- 接入网关的应用。密钥只存哈希：库泄露了也拿不到能用的密钥
CREATE TABLE app (
  id         BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  name       VARCHAR(64) NOT NULL,
  key_hash   CHAR(64)    NOT NULL COMMENT '应用密钥的 SHA-256',
  key_tail   CHAR(4)     NOT NULL COMMENT '末 4 位，给人辨认用',
  enabled    TINYINT(1)  NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_name (name),
  UNIQUE KEY uk_key_hash (key_hash)
) COMMENT '接入的应用';

-- 应用里的用户，第一次调用时自动登记。不同应用的同名用户是两个人
CREATE TABLE app_user (
  id         BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  app_id     BIGINT UNSIGNED NOT NULL,
  name       VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL COMMENT '应用传来的用户名，区分大小写',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_app_name (app_id, name)
) COMMENT '用户';

CREATE TABLE provider (
  id         BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  name       VARCHAR(32)  NOT NULL,
  kind       VARCHAR(16)  NOT NULL COMMENT 'deepseek / kimi / minimax，决定用哪套接口差异',
  base_url   VARCHAR(255) NOT NULL,
  key_cipher VARBINARY(512) NULL COMMENT 'AES-GCM 加密后的 API 密钥',
  key_tail   VARCHAR(4)   NOT NULL DEFAULT '',
  enabled    TINYINT(1)   NOT NULL DEFAULT 1,
  updated_at DATETIME(3)  NOT NULL,
  UNIQUE KEY uk_name (name)
) COMMENT '上游 API';

CREATE TABLE model (
  id              BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  name            VARCHAR(64) NOT NULL COMMENT '应用请求时写的名字',
  provider_id     BIGINT UNSIGNED NOT NULL,
  upstream_name   VARCHAR(64) NOT NULL COMMENT '上游真正的模型名',
  max_output      INT NOT NULL DEFAULT 8192 COMMENT '一次最多生成多少 token，预扣按它算',
  price_hit       DECIMAL(10,4) NOT NULL DEFAULT 0 COMMENT '输入（命中缓存）元/百万 token',
  price_miss      DECIMAL(10,4) NOT NULL DEFAULT 0 COMMENT '输入（没命中）',
  price_out       DECIMAL(10,4) NOT NULL DEFAULT 0 COMMENT '输出',
  peak_multiplier DECIMAL(4,2)  NOT NULL DEFAULT 1 COMMENT '高峰时段价格乘几，1 = 不分时段',
  enabled         TINYINT(1) NOT NULL DEFAULT 1,
  UNIQUE KEY uk_name (name),
  KEY idx_provider (provider_id)
) COMMENT '模型';

-- 一个用户在一家 API 上的额度。user_id = 0 是默认配额，给没单独设置的人用
CREATE TABLE quota (
  id          BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  user_id     BIGINT UNSIGNED NOT NULL,
  provider_id BIGINT UNSIGNED NOT NULL,
  period      VARCHAR(8) NOT NULL COMMENT 'day / month',
  token_limit BIGINT NOT NULL,
  updated_at  DATETIME(3) NOT NULL,
  UNIQUE KEY uk_user_provider (user_id, provider_id)
) COMMENT '配额';

-- 用了多少。每次调用同时记"今天"和"本月"两行，所以配额在按天、按月之间切换时数字都是对的。
-- 到了新的一天、新的一月就是新的一行，不用定时清零
CREATE TABLE quota_usage (
  id          BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  user_id     BIGINT UNSIGNED NOT NULL,
  provider_id BIGINT UNSIGNED NOT NULL,
  period_key  VARCHAR(10) NOT NULL COMMENT '2026-12-19 或 2026-12',
  used        BIGINT NOT NULL DEFAULT 0 COMMENT '已结算的 token',
  reserved    BIGINT NOT NULL DEFAULT 0 COMMENT '进行中的请求占住的 token',
  UNIQUE KEY uk_user_provider_period (user_id, provider_id, period_key)
) COMMENT '配额用量';

CREATE TABLE request_log (
  id                BIGINT UNSIGNED PRIMARY KEY AUTO_INCREMENT,
  request_id        CHAR(16) NOT NULL,
  app_id            BIGINT UNSIGNED NOT NULL,
  user_id           BIGINT UNSIGNED NOT NULL,
  provider_id       BIGINT UNSIGNED NOT NULL,
  model_name        VARCHAR(64) NOT NULL,
  stream            TINYINT(1) NOT NULL,
  status            VARCHAR(12) NOT NULL COMMENT 'pending 进行中 / ok / failed / canceled 中途断开 / expired 超时释放',
  reserved_tokens   BIGINT NOT NULL,
  day_key           CHAR(10) NOT NULL COMMENT '预扣记在哪一天，结算时还到同一行（跨零点也不会错）',
  month_key         CHAR(7)  NOT NULL,
  prompt_tokens     BIGINT NOT NULL DEFAULT 0,
  cached_tokens     BIGINT NOT NULL DEFAULT 0 COMMENT '输入里命中缓存的部分',
  completion_tokens BIGINT NOT NULL DEFAULT 0,
  reasoning_tokens  BIGINT NOT NULL DEFAULT 0 COMMENT '输出里思考过程的部分',
  total_tokens      BIGINT NOT NULL DEFAULT 0,
  estimated         TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1 = 没拿到真实用量，是估算的',
  cost              DECIMAL(14,6) NOT NULL DEFAULT 0 COMMENT '元，按请求当时的单价算',
  first_token_ms    INT NOT NULL DEFAULT 0,
  duration_ms       INT NOT NULL DEFAULT 0,
  error             VARCHAR(500) NOT NULL DEFAULT '',
  created_at        DATETIME(3) NOT NULL,
  KEY idx_created (created_at),
  KEY idx_user_created (user_id, created_at),
  KEY idx_status_created (status, created_at)
) COMMENT '请求明细';

-- 三家 API 和几个模型。价格是 2026-12-19 从官方文档抄的（DeepSeek 存空闲时段价，高峰乘 2）；Kimi 的要自己填
INSERT INTO provider (id, name, kind, base_url, updated_at) VALUES
  (1, 'DeepSeek', 'deepseek', 'https://api.deepseek.com',    NOW(3)),
  (2, 'Kimi',     'kimi',     'https://api.moonshot.cn/v1',  NOW(3)),
  (3, 'MiniMax',  'minimax',  'https://api.minimax.cn/v1',   NOW(3));

INSERT INTO model (name, provider_id, upstream_name, max_output, price_hit, price_miss, price_out, peak_multiplier) VALUES
  ('deepseek-flash',     1, 'deepseek-flash',     8192,  0.02, 1.00, 4.00,  2),
  ('deepseek-v4-pro',    1, 'deepseek-v4-pro',    8192,  0.15, 4.50, 13.50, 2),
  ('kimi-k3',            2, 'kimi-k3',            16384, 0,    0,    0,     1),
  ('kimi-k2.6',          2, 'kimi-k2.6',          8192,  0,    0,    0,     1), -- 便宜、能关思考，但官方说 2026 年 12 月底下线
  ('MiniMax-M3',         3, 'MiniMax-M3',         8192,  0.42, 2.10, 8.40,  1),
  ('MiniMax-M4',         3, 'MiniMax-M4',         16384, 0.30, 5.00, 20.00, 1),
  ('MiniMax-M3.1-Flash', 3, 'MiniMax-M3.1-Flash', 16384, 0.10, 1.00, 4.00,  1);

-- 默认配额：每人每家每月 100 万 token
INSERT INTO quota (user_id, provider_id, period, token_limit, updated_at) VALUES
  (0, 1, 'month', 1000000, NOW(3)), (0, 2, 'month', 1000000, NOW(3)), (0, 3, 'month', 1000000, NOW(3));
