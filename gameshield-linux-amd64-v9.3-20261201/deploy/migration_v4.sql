-- =====================================================================
-- GameShield v4 增量升级脚本 (从 v3 升级; 全新安装可直接用 schema.sql)
-- 功能: 自动分组绑定 / 租户流量与终端监控 / 状态码耗时指标 / 回源首字节耗时
-- 用法: mysql -u root -p gameshield < deploy/migration_v4.sql
-- 说明: 全部为 ADD COLUMN / CREATE TABLE IF NOT EXISTS, 可重复执行
-- =====================================================================
USE gameshield;

-- 1) 链路日志: 回源首字节耗时 (TTFB) 与回源 HTTP 状态码
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='request_logs' AND COLUMN_NAME='upstream_first_byte_ms');
SET @sql := IF(@col=0,
  'ALTER TABLE request_logs ADD COLUMN upstream_first_byte_ms INT UNSIGNED NOT NULL DEFAULT 0 AFTER upstream_connect_ms',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='request_logs' AND COLUMN_NAME='upstream_status');
SET @sql := IF(@col=0,
  'ALTER TABLE request_logs ADD COLUMN upstream_status SMALLINT UNSIGNED NOT NULL DEFAULT 0 AFTER upstream_first_byte_ms',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- 2) 租户终端活跃会话: 每个 SDK 客户端上报一次 (app_key + terminal_id 去重)
CREATE TABLE IF NOT EXISTS app_terminals (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id       BIGINT UNSIGNED NOT NULL,
  terminal_id  VARCHAR(64)  NOT NULL,             -- SDK 生成的终端唯一标识
  client_type  VARCHAR(32)  NOT NULL DEFAULT 'unknown', -- go/java/ws/android/ios/web
  client_ip    VARCHAR(64)  NOT NULL DEFAULT '',
  country      CHAR(2)      NOT NULL DEFAULT 'ZZ',
  version      VARCHAR(32)  NOT NULL DEFAULT '',
  first_seen   DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  last_seen    DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_app_seen (app_id, last_seen),
  UNIQUE KEY uk_app_terminal (app_id, terminal_id)
) ENGINE=InnoDB;

-- 3) 分钟级租户指标: 带宽/连接/活跃终端/状态码/耗时分位
CREATE TABLE IF NOT EXISTS app_metric_minutes (
  id             BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id         BIGINT UNSIGNED NOT NULL,
  ts             DATETIME     NOT NULL,
  bytes_in       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  bytes_out      BIGINT UNSIGNED NOT NULL DEFAULT 0,
  peak_bps       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  connections    INT UNSIGNED NOT NULL DEFAULT 0,
  active_terms   INT UNSIGNED NOT NULL DEFAULT 0,
  req_total      INT UNSIGNED NOT NULL DEFAULT 0,
  req_success    INT UNSIGNED NOT NULL DEFAULT 0,
  req_failed     INT UNSIGNED NOT NULL DEFAULT 0,
  upstream_2xx   INT UNSIGNED NOT NULL DEFAULT 0,
  upstream_4xx   INT UNSIGNED NOT NULL DEFAULT 0,
  upstream_5xx   INT UNSIGNED NOT NULL DEFAULT 0,
  duration_sum   BIGINT UNSIGNED NOT NULL DEFAULT 0,
  duration_max   INT UNSIGNED NOT NULL DEFAULT 0,
  duration_p95   INT UNSIGNED NOT NULL DEFAULT 0,
  duration_p99   INT UNSIGNED NOT NULL DEFAULT 0,
  ttfb_sum       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  ttfb_count     INT UNSIGNED NOT NULL DEFAULT 0,
  INDEX idx_app_ts (app_id, ts)
) ENGINE=InnoDB;

-- 4) 自动分组绑定表: APP → 节点组, 由控制台自动计算并写入
CREATE TABLE IF NOT EXISTS app_group_bindings (
  app_id       BIGINT UNSIGNED NOT NULL PRIMARY KEY,
  node_group   VARCHAR(64)  NOT NULL,
  reason       VARCHAR(255) NOT NULL DEFAULT '',
  auto         TINYINT(1)   NOT NULL DEFAULT 1,
  bound_at     DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB;

-- 5) 慢 URL / ServiceID 聚合 (耗时图与 P95/P99 按业务标识)
CREATE TABLE IF NOT EXISTS app_service_metrics (
  id             BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id         BIGINT UNSIGNED NOT NULL,
  ts             DATETIME     NOT NULL,
  service_id     VARCHAR(32)  NOT NULL,
  req_count      INT UNSIGNED NOT NULL DEFAULT 0,
  avg_ms         INT UNSIGNED NOT NULL DEFAULT 0,
  p95_ms         INT UNSIGNED NOT NULL DEFAULT 0,
  p99_ms         INT UNSIGNED NOT NULL DEFAULT 0,
  error_rate     DECIMAL(6,3) NOT NULL DEFAULT 0,
  INDEX idx_app_ts (app_id, ts),
  INDEX idx_app_svc (app_id, service_id, ts)
) ENGINE=InnoDB;
