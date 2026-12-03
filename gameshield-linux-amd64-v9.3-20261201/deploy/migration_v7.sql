-- =====================================================================
-- GameShield v6 -> v7 增量迁移
--   1) 全局异常通知配置 (Telegram)
--   2) 异常通知日志 (后台可查)
-- 全部语句幂等, 可重复执行。
-- =====================================================================

-- 通知配置: 单行表 (id 恒为 1)
CREATE TABLE IF NOT EXISTS alert_settings (
  id         TINYINT UNSIGNED NOT NULL DEFAULT 1,
  enabled    TINYINT(1)  NOT NULL DEFAULT 0,
  bot_token  VARCHAR(128) NOT NULL DEFAULT '',
  chat_id    VARCHAR(64)  NOT NULL DEFAULT '',
  min_level  ENUM('info','warning','critical') NOT NULL DEFAULT 'info',
  types      TEXT,                                  -- 逗号分隔的类型; 空 = 全部异常
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (id)
) ENGINE=InnoDB;

INSERT IGNORE INTO alert_settings (id) VALUES (1);

-- 异常通知日志
CREATE TABLE IF NOT EXISTS alert_logs (
  id        BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  ts        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  level     ENUM('info','warning','critical') NOT NULL DEFAULT 'info',
  type      VARCHAR(32)  NOT NULL DEFAULT '',
  title     VARCHAR(200) NOT NULL DEFAULT '',
  detail    TEXT,
  app_id    BIGINT UNSIGNED NOT NULL DEFAULT 0,
  node_id   BIGINT UNSIGNED NOT NULL DEFAULT 0,
  tg_status ENUM('pending','sent','skipped','failed') NOT NULL DEFAULT 'pending',
  tg_error  VARCHAR(255) NOT NULL DEFAULT '',
  INDEX idx_ts (ts),
  INDEX idx_type (type),
  INDEX idx_level (level)
) ENGINE=InnoDB;
