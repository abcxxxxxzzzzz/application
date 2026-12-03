-- ============================================================
-- Enterprise Admin Panel — Database Schema
-- MySQL 5.7+ / 8.0+
-- Cron 表达式统一为 6 位：秒 分 时 日 月 周
-- ============================================================

CREATE DATABASE IF NOT EXISTS enterprise_admin
  DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
USE enterprise_admin;

-- ============================================================
-- 管理员表（含 MFA 字段）
-- ============================================================
CREATE TABLE IF NOT EXISTS admins (
    id            INT AUTO_INCREMENT PRIMARY KEY,
    username      VARCHAR(64)  NOT NULL UNIQUE,
    password      VARCHAR(255) NOT NULL COMMENT 'bcrypt hash',
    email         VARCHAR(128) DEFAULT NULL,
    mfa_enabled   TINYINT(1)   DEFAULT 0 COMMENT '是否开启二次认证 0=否 1=是',
    mfa_secret    VARCHAR(64)  DEFAULT NULL COMMENT 'TOTP密钥(base32)',
    last_login    DATETIME     DEFAULT NULL,
    status        TINYINT(1)   DEFAULT 1 COMMENT '1=启用 0=禁用',
    created_at    DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_at    DATETIME     DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_username (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='管理员表';

-- ============================================================
-- 组表
-- ============================================================
CREATE TABLE IF NOT EXISTS groups (
    id                 INT AUTO_INCREMENT PRIMARY KEY,
    name               VARCHAR(128) NOT NULL,
    description        TEXT,
    status             TINYINT(1) DEFAULT 1 COMMENT '1=启用 0=禁用',
    sort_order         INT         DEFAULT 0,
    -- Telegram 异常告警：按组绑定 Bot，检测结果为 fail/error 时推送到该 Chat
    tg_chat_id         VARCHAR(64)  DEFAULT NULL COMMENT 'Telegram Chat ID',
    tg_token           VARCHAR(255) DEFAULT NULL COMMENT 'Telegram Bot Token（明文仅存服务端，接口不下发）',
    tg_notify_enabled  TINYINT(1)   NOT NULL DEFAULT 1 COMMENT '该组异常通知开关 1=启用 0=关闭',
    created_at         DATETIME    DEFAULT CURRENT_TIMESTAMP,
    updated_at         DATETIME    DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_status (status),
    INDEX idx_sort (sort_order),
    INDEX idx_tg_notify (tg_notify_enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='组表（含 Telegram 告警绑定）';

-- ============================================================
-- 域名表（检测目标：域名 或 IP）
-- domain 全局唯一（uk_domain，忽略大小写），入库前统一去首尾空格并转小写
-- 无记录级 status 字段：定时任务完全按各检测开关筛选目标
-- 每次检测的历史明细存 check_results 表
-- ============================================================
CREATE TABLE IF NOT EXISTS domains (
    id                INT AUTO_INCREMENT PRIMARY KEY,
    group_id          INT          NOT NULL,
    domain            VARCHAR(255) NOT NULL COMMENT '域名 或 IP 地址（不含路径，全局唯一）',
    path              VARCHAR(255) DEFAULT '/' COMMENT 'HTTP(S) 探测路径，如 /api/health；默认根路径',
    target_kind       VARCHAR(16)  DEFAULT 'domain' COMMENT 'domain=域名 ip=IP地址，仅用于业务筛选，页面不展示',
    protocol          VARCHAR(10)  DEFAULT 'http' COMMENT '状态检测类型 tcp/http/https',
    port              INT          DEFAULT 80 COMMENT '检测端口',
    remark            TEXT,

    -- 状态检测开关与结果（最新值）
    check_enabled     TINYINT(1)   DEFAULT 1 COMMENT '状态检测开关 1=启用 0=关闭',
    check_status      INT          DEFAULT -1 COMMENT '状态检测结果 -1=未知 0=异常 1=正常',

    -- SSL 证书检测
    ssl_enabled       TINYINT(1)   DEFAULT 1 COMMENT 'SSL证书检测开关，默认启用',
    ssl_not_before    DATETIME     DEFAULT NULL COMMENT '证书开始时间',
    ssl_not_after     DATETIME     DEFAULT NULL COMMENT '证书过期时间',
    ssl_days_left     INT          DEFAULT -1 COMMENT '证书倒计天数 -1=未检测',

    -- WHOIS 到期检测
    whois_enabled     TINYINT(1)   DEFAULT 1 COMMENT 'WHOIS到期检测开关，默认启用',
    domain_expire_at  DATETIME     DEFAULT NULL COMMENT '域名过期时间',
    whois_days_left   INT          DEFAULT -1 COMMENT '域名到期倒计天数 -1=未检测',

    -- ICP 备案检测
    icp_enabled       TINYINT(1)   DEFAULT 0 COMMENT 'ICP备案检测开关，默认关闭',
    icp_filed         INT          DEFAULT -1 COMMENT 'ICP备案 -1=未知 0=未备案 1=已备案',
    icp_number        VARCHAR(64)  DEFAULT NULL COMMENT 'ICP备案号',

    -- GOOGLE 爆红检测
    google_enabled    TINYINT(1)   DEFAULT 0 COMMENT 'GOOGLE爆红检测开关，默认关闭',
    google_safe       INT          DEFAULT -1 COMMENT 'Google安全 -1=未知 0=爆红 1=安全',

    -- 通用检测结果（最新值）
    http_status_code  INT          DEFAULT 0 COMMENT 'HTTP(S)状态码；TCP检测时为0',
    http_response_ms  INT          DEFAULT 0 COMMENT '响应耗时(ms)',

    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_at        DATETIME     DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_group (group_id),
    -- 检测目标全局唯一（忽略大小写由 utf8mb4_unicode_ci 保证）；前缀 191 兼容老版本索引长度限制
    UNIQUE KEY uk_domain (domain(191)),
    INDEX idx_target_kind (target_kind),
    INDEX idx_check_enabled (check_enabled),
    INDEX idx_ssl_enabled (ssl_enabled),
    INDEX idx_whois_enabled (whois_enabled),
    INDEX idx_icp_enabled (icp_enabled),
    INDEX idx_google_enabled (google_enabled),
    INDEX idx_ssl_days (ssl_days_left),
    CONSTRAINT fk_domain_group FOREIGN KEY (group_id)
        REFERENCES groups(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='域名表';

-- ============================================================
-- 定时检测结果表（每次任务执行、每个目标一条）
-- 支持按任务类型 / 目标 / 结果 / 时间范围筛选查询
-- 由 log_cleanup 任务按 LOG_RETENTION_DAYS（默认3天）清理
-- ============================================================
CREATE TABLE IF NOT EXISTS check_results (
    id            BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id       INT          DEFAULT 0 COMMENT '来源任务ID',
    task_type     VARCHAR(32)  NOT NULL COMMENT 'tcp_check/http_check/ssl_check/whois_check/icp_check/google_check',
    domain_id     INT          DEFAULT 0 COMMENT '检测目标记录ID',
    target        VARCHAR(255) NOT NULL COMMENT '域名 或 IP',
    group_name    VARCHAR(128) DEFAULT NULL COMMENT '所属组（冗余，便于历史查询）',
    result        VARCHAR(16)  NOT NULL DEFAULT 'pending' COMMENT 'pending=占位待检测 success=正常 fail=异常 error=检测出错',
    status_code   INT          DEFAULT 0 COMMENT 'HTTP(S)状态码',
    days_left     INT          DEFAULT -1 COMMENT '通用剩余天数（证书/域名）-1=无',
    message       TEXT COMMENT '结果说明',
    -- WHOIS / ICP / GOOGLE 专属结果列（占位阶段为 -1 / NULL，二开补逻辑后自动填充）
    whois_days_left   INT          DEFAULT -1 COMMENT '域名到期倒计天数 -1=未检测',
    domain_expire_at  DATETIME     DEFAULT NULL COMMENT '域名过期时间',
    icp_filed         INT          DEFAULT -1 COMMENT 'ICP备案 -1=未知 0=未备案 1=已备案',
    icp_number        VARCHAR(64)  DEFAULT NULL COMMENT 'ICP备案号',
    google_safe       INT          DEFAULT -1 COMMENT 'Google安全 -1=未知 0=爆红 1=安全',
    created_at    DATETIME     DEFAULT CURRENT_TIMESTAMP COMMENT '检测时间',
    INDEX idx_task_type (task_type),
    INDEX idx_target (target(191)),
    INDEX idx_result (result),
    INDEX idx_task_id (task_id),
    INDEX idx_domain_id (domain_id),
    INDEX idx_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='定时检测结果';

-- ============================================================
-- 事件提醒表
-- 提醒事件 + 提醒时间 + 事件状态，由 event_remind 任务执行：
--   到期后按任务 JSON 参数里的 tg_chat / tg_token 推送 Telegram；
--   标记已处理后，monthly 事件自动把 remind_at 滚动到下个月同一天（月末钳制）。
-- ============================================================
CREATE TABLE IF NOT EXISTS event_reminders (
    id                INT AUTO_INCREMENT PRIMARY KEY,
    title             VARCHAR(255) NOT NULL COMMENT '提醒事件',
    content           TEXT COMMENT '事件内容/备注',
    remind_at         DATETIME     NOT NULL COMMENT '提醒时间（下次提醒）',
    days_left         INT          NOT NULL DEFAULT 0 COMMENT '提醒倒计时天数：>0 剩余天数 0 今天到期 <0 已超时天数（每小时重算）',
    note              VARCHAR(32)  DEFAULT NULL COMMENT '提醒备注：时间还早/记得处理/加急处理/未处理/已处理（每小时重算）',
    status            VARCHAR(16)  NOT NULL DEFAULT 'not_yet' COMMENT 'not_yet=还未到 pending=待处理 done=已处理 unhandled=未处理 disabled=已停用',
    repeat_type       VARCHAR(16)  NOT NULL DEFAULT 'monthly' COMMENT 'monthly=每月重复 none=不重复',
    last_reminded_at  DATETIME     DEFAULT NULL COMMENT '上次成功提醒时间（冷却去重用）',
    last_handled_at   DATETIME     DEFAULT NULL COMMENT '上次标记已处理时间',
    remind_count      INT          NOT NULL DEFAULT 0 COMMENT '本周期已提醒次数',
    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_at        DATETIME     DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_status (status),
    INDEX idx_remind_at (remind_at),
    INDEX idx_days_left (days_left),
    INDEX idx_repeat (repeat_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='事件提醒表';

-- ============================================================
-- 定时任务表
-- ============================================================
CREATE TABLE IF NOT EXISTS tasks (
    id            INT AUTO_INCREMENT PRIMARY KEY,
    name          VARCHAR(128) NOT NULL,
    cron_spec     VARCHAR(64)  NOT NULL COMMENT 'cron表达式 6位: 秒 分 时 日 月 周',
    target_type   VARCHAR(32)  NOT NULL COMMENT 'tcp_check/http_check/ssl_check/whois_check/icp_check/google_check/event_remind/log_cleanup/domain_stats/custom',
    params        TEXT         COMMENT '任务级 JSON 参数（如 event_remind 的 tg_chat/tg_token/interval_min）',
    status        VARCHAR(16)  DEFAULT 'stopped' COMMENT 'running/stopped/paused',
    last_run      DATETIME     DEFAULT NULL,
    next_run      DATETIME     DEFAULT NULL,
    result        TEXT,
    created_at    DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_at    DATETIME     DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_status (status),
    INDEX idx_target_type (target_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='定时任务表';

-- ============================================================
-- 接口请求日志表
-- ============================================================
CREATE TABLE IF NOT EXISTS request_logs (
    id            BIGINT AUTO_INCREMENT PRIMARY KEY,
    method        VARCHAR(10)  NOT NULL,
    path          VARCHAR(512) NOT NULL,
    status_code   INT,
    ip            VARCHAR(64),
    user_agent    VARCHAR(512),
    duration      INT COMMENT '请求耗时(毫秒)',
    params        TEXT,
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_path (path(191)),
    INDEX idx_method (method),
    INDEX idx_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='接口请求日志';

-- ============================================================
-- 默认管理员
-- ============================================================
-- 这里**刻意不插入**管理员记录：
--   bcrypt 哈希无法在 SQL 里按 ADMIN_PASS 生成，写死一个哈希会导致
--   「文档说密码是 admin123，实际却登录不上」的问题（历史上就踩过）。
--   管理员统一由程序首次启动时用 ADMIN_PASS 创建（见 main.go ensureDefaultAdmin）。
--
-- 如需手工建管理员，请用程序自带的命令（bcrypt 由程序生成）：
--   ./enterprise-admin -reset-pass 你的新密码 [-reset-user admin]
--
-- 若旧库已存在密码未知的占位管理员（哈希为 $2a$10$N9qo8uLOickgx2ZMRZoMye...），
-- 程序启动时会自动把它重置为 ADMIN_PASS，并在日志里打印一条 WARN。

-- ============================================================
-- 7 个默认定时任务（幂等：按 target_type 判重）
-- 3 个真实检测 + 3 个占位 + 1 个日志清理；默认 stopped，请在后台「定时任务」页面按需启动
-- 任务不绑定目标 ID：执行时自动扫描 domains 表按检测开关筛选目标
-- ============================================================
INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT 'TCP端口检测（每15秒）', '*/15 * * * * *', 'tcp_check', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'tcp_check');

INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT 'HTTP|HTTPS状态码检测（每30秒）', '*/30 * * * * *', 'http_check', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'http_check');

INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT 'SSL证书检测（每小时）', '0 0 * * * *', 'ssl_check', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'ssl_check');

INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT 'WHOIS到期检测（每天03:00）', '0 0 3 * * *', 'whois_check', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'whois_check');

INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT 'ICP备案检测（每小时）', '0 30 * * * *', 'icp_check', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'icp_check');

INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT 'GOOGLE爆红检测（每10分钟）', '0 */10 * * * *', 'google_check', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'google_check');

INSERT INTO tasks (name, cron_spec, target_type, params, status)
SELECT '事件提醒（每小时）', '0 0 * * * *', 'event_remind', '{"interval_min":60}', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'event_remind');

INSERT INTO tasks (name, cron_spec, target_type, status)
SELECT '日志清理（每天03:30，保留3天）', '0 30 3 * * *', 'log_cleanup', 'stopped' FROM DUAL
WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE target_type = 'log_cleanup');

-- ============================================================
-- 旧库升级（可选）
-- 程序启动时的 AutoMigrate 会自动为新表加列，无需手工执行。
-- 如需在不停机的情况下预先加列，可按下面语句执行（MySQL 5.7 不支持 ADD COLUMN IF NOT EXISTS，
-- 已存在同名列时会报错，忽略即可）：
--
-- ALTER TABLE groups ADD COLUMN tg_chat_id VARCHAR(64) DEFAULT NULL COMMENT 'Telegram Chat ID';
-- ALTER TABLE groups ADD COLUMN tg_token VARCHAR(255) DEFAULT NULL COMMENT 'Telegram Bot Token';
-- ALTER TABLE groups ADD COLUMN tg_notify_enabled TINYINT(1) DEFAULT 1 COMMENT '异常通知开关';
-- ALTER TABLE check_results ADD COLUMN whois_days_left INT DEFAULT -1 COMMENT '域名到期倒计天数';
-- ALTER TABLE check_results ADD COLUMN domain_expire_at DATETIME DEFAULT NULL COMMENT '域名过期时间';
-- ALTER TABLE check_results ADD COLUMN icp_filed INT DEFAULT -1 COMMENT 'ICP备案结果';
-- ALTER TABLE check_results ADD COLUMN icp_number VARCHAR(64) DEFAULT NULL COMMENT 'ICP备案号';
-- ALTER TABLE check_results ADD COLUMN google_safe INT DEFAULT -1 COMMENT 'Google安全结果';
--
-- 本轮（事件提醒）：
-- CREATE TABLE IF NOT EXISTS event_reminders (...);  -- 见上方完整建表语句
-- ALTER TABLE tasks ADD COLUMN params TEXT COMMENT '任务级 JSON 参数';
--
-- 本轮（探测路径）：
-- ALTER TABLE domains ADD COLUMN path VARCHAR(255) DEFAULT '/' COMMENT 'HTTP(S) 探测路径';
-- 老库里 domain 带路径的行（如 example.com/api）程序启动时会自动拆分到 path 列，
-- 无需手工处理；若有冲突会在启动日志里打印 WARN。
--
-- 本轮（检测目标唯一）：
-- 先清理历史重复行（保留 id 最小的一条），再加唯一索引，否则会因重复值失败：
-- DELETE d1 FROM domains d1 JOIN domains d2
--   ON d1.domain = d2.domain AND d1.id > d2.id;
-- ALTER TABLE domains ADD UNIQUE KEY uk_domain (domain(191));
--
-- 本轮（提醒倒计时 + 提醒备注）：
-- ALTER TABLE event_reminders ADD COLUMN days_left INT NOT NULL DEFAULT 0 COMMENT '倒计时天数';
-- ALTER TABLE event_reminders ADD COLUMN note VARCHAR(32) DEFAULT NULL COMMENT '提醒备注';
-- ALTER TABLE event_reminders MODIFY COLUMN status VARCHAR(16) NOT NULL DEFAULT 'not_yet'
--   COMMENT 'not_yet/pending/done/unhandled/disabled';
-- ============================================================
