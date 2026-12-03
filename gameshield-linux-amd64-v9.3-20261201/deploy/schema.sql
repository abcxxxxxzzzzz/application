-- =====================================================================
-- GameShield 游戏盾 —— 控制中心数据库 Schema (MySQL 8.0+)
-- 多节点自管集群 / 节点心跳 / 国家ACL / IP黑名单 / CC策略 / 链路日志
-- =====================================================================

CREATE DATABASE IF NOT EXISTS gameshield
  DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
USE gameshield;

-- 管理员账号由控制中心启动时自动创建 (默认 admin / admin@2026, 可用 ADMIN_PASSWORD 覆盖)
CREATE TABLE IF NOT EXISTS admin_users (
  id            BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  username      VARCHAR(64)  NOT NULL UNIQUE,
  password_hash VARCHAR(255) NOT NULL,
  role          VARCHAR(16)  NOT NULL DEFAULT 'admin',
  created_at    DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  last_login_at DATETIME     NULL
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 1. 多 APP 独立租户
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS apps (
  id                 BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  name               VARCHAR(128) NOT NULL,
  app_key            CHAR(32)     NOT NULL UNIQUE,
  app_secret         CHAR(64)     NOT NULL,
  app_secret_prev    CHAR(64)     NULL,
  secret_rotated_at  DATETIME     NULL,
  salt               CHAR(32)     NOT NULL,
  node_group         VARCHAR(64)  NOT NULL DEFAULT 'default',  -- 绑定节点组(大客户独立/中小共享)
  bandwidth_quota_mbps INT UNSIGNED NOT NULL DEFAULT 100,
  qps_quota          INT UNSIGNED NOT NULL DEFAULT 1000,
  status             ENUM('active','suspended') NOT NULL DEFAULT 'active',
  created_at         DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at         DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  INDEX idx_app_secret (app_secret)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 2. 转发规则
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS forward_rules (
  id               BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id           BIGINT UNSIGNED NOT NULL,
  service_id       VARCHAR(32)  NOT NULL,
  protocol         ENUM('tcp','udp') NOT NULL,
  listen_port      INT UNSIGNED NOT NULL,
  origin_ip        VARCHAR(64)  NOT NULL,
  origin_port      INT UNSIGNED NOT NULL,
  passthrough_mode ENUM('toa','proxy_protocol_v1','proxy_protocol_v2','none') NOT NULL DEFAULT 'proxy_protocol_v2',
  enabled          TINYINT(1)   NOT NULL DEFAULT 1,
  created_at       DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at       DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_app_service (app_id, service_id),
  INDEX idx_app (app_id)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 3. 自管节点 (替代原 GA 实例; 子节点部署在任意云/IDC)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS nodes (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  name         VARCHAR(64) NOT NULL,
  region       VARCHAR(32) NOT NULL DEFAULT '',   -- 地域描述
  country      CHAR(2)     NOT NULL DEFAULT 'CN', -- 节点所在国家 ISO 代码
  public_ip    VARCHAR(64) NOT NULL,
  tcp_port     INT UNSIGNED NOT NULL DEFAULT 9001,
  udp_port     INT UNSIGNED NOT NULL DEFAULT 9002,
  isp          VARCHAR(32) NOT NULL DEFAULT 'multi',
  node_group   VARCHAR(64) NOT NULL DEFAULT 'default',
  weight       INT UNSIGNED NOT NULL DEFAULT 100,
  load_pct     INT UNSIGNED NOT NULL DEFAULT 0,
  status       ENUM('online','offline','drain') NOT NULL DEFAULT 'online', -- 管理状态
  availability TINYINT UNSIGNED NOT NULL DEFAULT 100, -- 控制计算出的可用率 0-100
  last_seen    DATETIME    NULL,               -- 最近心跳时间 (调度筛选依据)
  created_at   DATETIME    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_group (node_group),
  INDEX idx_last_seen (last_seen)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 3.1 GA 加速接入点 (逻辑节点: 一个物理节点可绑定多个 GA 区域入口)
--     玩家连 GA 加速 IP -> GA 回源到 backend_node_id 对应的自管节点
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS ga_endpoints (
  id              BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  name            VARCHAR(64) NOT NULL,             -- 如 "GA-华东"
  accelerator_id  VARCHAR(64) NOT NULL DEFAULT '',  -- 阿里云 GA 实例 ID (人工登记)
  region          VARCHAR(32) NOT NULL DEFAULT '',  -- 加速区域, 如 cn-hangzhou
  country         CHAR(2)     NOT NULL DEFAULT 'CN',
  public_ip       VARCHAR(64) NOT NULL,             -- GA 加速 IP (Anycast)
  tcp_port        INT UNSIGNED NOT NULL,            -- GA 监听 TCP 端口, 由用户按 GA 实际配置手动填写
  udp_port        INT UNSIGNED NOT NULL,            -- GA 监听 UDP 端口, 不固定
  backend_node_id BIGINT UNSIGNED NOT NULL,         -- 回源的物理节点 nodes.id
  node_group      VARCHAR(64) NOT NULL DEFAULT 'default',
  weight          INT UNSIGNED NOT NULL DEFAULT 100,
  enabled         TINYINT(1)  NOT NULL DEFAULT 1,
  created_at      DATETIME    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_backend (backend_node_id),
  INDEX idx_group (node_group)
) ENGINE=InnoDB;

-- 节点心跳历史 (保留7天, 用于画可用性趋势)
CREATE TABLE IF NOT EXISTS node_health_samples (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  node_id      BIGINT UNSIGNED NOT NULL,
  ts           DATETIME    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  connections  INT UNSIGNED NOT NULL DEFAULT 0,
  new_conns    INT UNSIGNED NOT NULL DEFAULT 0,
  rps          INT UNSIGNED NOT NULL DEFAULT 0,
  cpu_pct      TINYINT UNSIGNED NOT NULL DEFAULT 0,
  mem_pct      TINYINT UNSIGNED NOT NULL DEFAULT 0,
  latency_ms   INT UNSIGNED NOT NULL DEFAULT 0,
  blocked      INT UNSIGNED NOT NULL DEFAULT 0,
  INDEX idx_node_ts (node_id, ts)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 4. 国家 ACL (来源国家允许/拒绝, app_id=0 表示全局)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS country_acl (
  id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id      BIGINT UNSIGNED NOT NULL DEFAULT 0,
  service_id  VARCHAR(32)  NOT NULL DEFAULT '',  -- 空=该APP全部业务
  mode        ENUM('allow','deny') NOT NULL,     -- allow=白名单, deny=黑名单
  countries   VARCHAR(255) NOT NULL,             -- ISO国家代码逗号分隔, 如 CN,SG,US; ZZ=未知国家
  enabled     TINYINT(1)   NOT NULL DEFAULT 1,
  note        VARCHAR(255) NULL,
  created_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_app (app_id)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 5. IP 黑名单 (支持单IP与CIDR段; app_id=0 表示全局)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS ip_blacklist (
  id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  ip_cidr     VARCHAR(64)  NOT NULL,
  app_id      BIGINT UNSIGNED NOT NULL DEFAULT 0,
  reason      ENUM('manual','bad_signature','replay','flood','scan','cc','country') NOT NULL,
  detail      VARCHAR(255) NULL,
  source_node BIGINT UNSIGNED NULL,
  banned_at   DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  expires_at  DATETIME     NULL,           -- NULL=永久
  enabled     TINYINT(1)   NOT NULL DEFAULT 1,
  UNIQUE KEY uk_cidr_app (ip_cidr, app_id),
  INDEX idx_ip (ip_cidr)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 6. CC 策略 (按 IP+业务 滑动窗口限流, 下发至网关执行)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS cc_policies (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id       BIGINT UNSIGNED NOT NULL DEFAULT 0,  -- 0=全局
  service_id   VARCHAR(32) NOT NULL DEFAULT '',     -- 空=全部业务
  window_sec   INT UNSIGNED NOT NULL DEFAULT 10,
  max_requests INT UNSIGNED NOT NULL DEFAULT 100,
  action       ENUM('reject','ban') NOT NULL DEFAULT 'reject', -- ban=同时写IP黑名单
  ban_minutes  INT UNSIGNED NOT NULL DEFAULT 60,
  enabled      TINYINT(1) NOT NULL DEFAULT 1,
  note         VARCHAR(255) NULL,
  created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_app (app_id)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 7. 请求链路日志 (每个业务流/UDP会话一条, 含完整回源信息)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS request_logs (
  id                  BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  trace_id            CHAR(24)     NOT NULL,
  node_id             BIGINT UNSIGNED NOT NULL,
  app_id              BIGINT UNSIGNED NOT NULL DEFAULT 0,
  service_id          VARCHAR(32)  NOT NULL DEFAULT '',
  protocol            ENUM('tcp','udp') NOT NULL,
  client_ip           VARCHAR(64)  NOT NULL,
  country             CHAR(2)      NOT NULL DEFAULT 'ZZ',
  client_port         INT UNSIGNED NOT NULL DEFAULT 0,
  connected_at        DATETIME(3)  NOT NULL,
  auth_result         ENUM('pass','bad_signature','replay','timeout','banned','country_denied','cc_denied') NOT NULL DEFAULT 'pass',
  country_result      VARCHAR(16)  NOT NULL DEFAULT 'pass',
  cc_result           VARCHAR(16)  NOT NULL DEFAULT 'pass',
  upstream_ip         VARCHAR(64)  NOT NULL DEFAULT '',
  upstream_port       INT UNSIGNED NOT NULL DEFAULT 0,
  upstream_mode       VARCHAR(32)  NOT NULL DEFAULT '',
  upstream_connected  TINYINT(1)   NOT NULL DEFAULT 0,
  upstream_connect_ms INT UNSIGNED NOT NULL DEFAULT 0,
  bytes_in            BIGINT UNSIGNED NOT NULL DEFAULT 0,
  bytes_out           BIGINT UNSIGNED NOT NULL DEFAULT 0,
  status              ENUM('success','rejected','upstream_failed','client_closed','timeout') NOT NULL DEFAULT 'success',
  close_reason        VARCHAR(255) NULL,
  duration_ms         INT UNSIGNED NOT NULL DEFAULT 0,
  detail              JSON         NULL,
  INDEX idx_trace (trace_id),
  INDEX idx_app_time (app_id, connected_at),
  INDEX idx_ip (client_ip),
  INDEX idx_country (country),
  INDEX idx_node (node_id),
  INDEX idx_time (connected_at)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 7.1 接口调用日志 (每次 HTTP 请求一条, 管理端/调度/节点内部接口全覆盖)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS api_call_logs (
  id           BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  trace_id     VARCHAR(32)  NOT NULL,            -- 与 X-Request-Id 一致
  method       VARCHAR(8)   NOT NULL,
  path         VARCHAR(255) NOT NULL,
  query        VARCHAR(512) NOT NULL DEFAULT '', -- 查询串 (敏感参数已脱敏)
  status       SMALLINT UNSIGNED NOT NULL,
  duration_ms  INT UNSIGNED NOT NULL DEFAULT 0,
  client_ip    VARCHAR(64)  NOT NULL DEFAULT '',
  source       VARCHAR(16)  NOT NULL DEFAULT 'unknown', -- admin / schedule / node / public
  req_body     TEXT NULL,                        -- 请求体摘要 (敏感字段已脱敏)
  resp_body    TEXT NULL,                        -- 响应体摘要 (截断)
  error        VARCHAR(512) NOT NULL DEFAULT '',
  called_at    DATETIME(3)  NOT NULL,
  INDEX idx_path (path),
  INDEX idx_status (status),
  INDEX idx_source (source),
  INDEX idx_time (called_at),
  INDEX idx_client (client_ip)
) ENGINE=InnoDB;

-- ---------------------------------------------------------------------
-- 8. 统计与安全事件 (保留7天由定时任务清理)
-- ---------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS traffic_stats (
  id            BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  node_id       BIGINT UNSIGNED NOT NULL,
  app_id        BIGINT UNSIGNED NOT NULL,
  ts            DATETIME    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  connections   INT UNSIGNED NOT NULL DEFAULT 0,
  new_conns     INT UNSIGNED NOT NULL DEFAULT 0,
  bytes_in      BIGINT UNSIGNED NOT NULL DEFAULT 0,
  bytes_out     BIGINT UNSIGNED NOT NULL DEFAULT 0,
  blocked_count INT UNSIGNED NOT NULL DEFAULT 0,
  INDEX idx_app_ts (app_id, ts)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS security_events (
  id         BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  app_id     BIGINT UNSIGNED NULL,
  node_id    BIGINT UNSIGNED NULL,
  src_ip     VARCHAR(64)  NOT NULL,
  event_type ENUM('bad_signature','replay','flood','scan','cc','country','ban','manual') NOT NULL,
  detail     VARCHAR(255) NULL,
  created_at DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_created (created_at),
  INDEX idx_src (src_ip)
) ENGINE=InnoDB;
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
-- =====================================================================
-- GameShield v5 增量升级脚本
-- 功能: APP 独占线路组 / 节点省份城市与默认节点标记 / 按来源城市调度
-- 用法: mysql -u root -p gameshield < deploy/migration_v5.sql
-- 说明: 全部为 ADD COLUMN / CREATE TABLE IF NOT EXISTS, 可重复执行
-- =====================================================================
USE gameshield;

-- 1) 节点增加省份/城市/默认标记 (用于按来源城市调度)
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='nodes' AND COLUMN_NAME='province');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN province VARCHAR(32) NOT NULL DEFAULT '''' AFTER region',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='nodes' AND COLUMN_NAME='city');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN city VARCHAR(32) NOT NULL DEFAULT '''' AFTER province',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='nodes' AND COLUMN_NAME='is_default');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN is_default TINYINT(1) NOT NULL DEFAULT 0 AFTER city',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- 2) 城市 -> 省份映射 (内置常见中国城市, 可手工扩充)
CREATE TABLE IF NOT EXISTS geo_city_province (
  city        VARCHAR(32) NOT NULL,
  province    VARCHAR(32) NOT NULL,
  alias       VARCHAR(255) NOT NULL DEFAULT '',
  PRIMARY KEY (city)
) ENGINE=InnoDB;

INSERT IGNORE INTO geo_city_province (city,province,alias) VALUES
 ('北京','北京','北京市|bj|beijing'),
 ('上海','上海','上海市|sh|shanghai'),
 ('广州','广东','广州市|gz|guangzhou'),
 ('深圳','广东','深圳市|sz|shenzhen'),
 ('杭州','浙江','杭州市|hz|hangzhou'),
 ('南京','江苏','南京市|nj|nanjing'),
 ('成都','四川','成都市|cd|chengdu'),
 ('重庆','重庆','重庆市|cq|chongqing'),
 ('武汉','湖北','武汉市|wh|wuhan'),
 ('西安','陕西','西安市|xa|xian'),
 ('苏州','江苏','苏州市|sz|suzhou'),
 ('天津','天津','天津市|tj|tianjin'),
 ('长沙','湖南','长沙市|cs|changsha'),
 ('郑州','河南','郑州市|zz|zhengzhou'),
 ('青岛','山东','青岛市|qd|qingdao'),
 ('济南','山东','济南市|jn|jinan'),
 ('厦门','福建','厦门市|xm|xiamen'),
 ('福州','福建','福州市|fz|fuzhou'),
 ('合肥','安徽','合肥市|hf|hefei'),
 ('昆明','云南','昆明市|km|kunming'),
 ('贵阳','贵州','贵阳市|gy|guiyang'),
 ('南宁','广西','南宁市|nn|nanning'),
 ('海口','海南','海口市|hk|haikou'),
 ('沈阳','辽宁','沈阳市|sy|shenyang'),
 ('大连','辽宁','大连市|dl|dalian'),
 ('哈尔滨','黑龙江','哈尔滨市|heb|haerbin'),
 ('长春','吉林','长春市|cc|changchun'),
 ('石家庄','河北','石家庄市|sjz'),
 ('太原','山西','太原市|ty|taiyuan'),
 ('南昌','江西','南昌市|nc|nanchang'),
 ('兰州','甘肃','兰州市|lz|lanzhou'),
 ('乌鲁木齐','新疆','乌鲁木齐市|wlmq'),
 ('呼和浩特','内蒙古','呼和浩特市|hhht'),
 ('银川','宁夏','银川市|yc|yinchuan'),
 ('西宁','青海','西宁市|xn|xining'),
 ('拉萨','西藏','拉萨市|ls|lasa'),
 ('无锡','江苏','无锡市|wx|wuxi'),
 ('宁波','浙江','宁波市|nb|ningbo'),
 ('温州','浙江','温州市|wz|wenzhou'),
 ('东莞','广东','东莞市|dg|dongguan'),
 ('佛山','广东','佛山市|fs|foshan'),
 ('珠海','广东','珠海市|zh|zhuhai'),
 ('惠州','广东','惠州市|hz|huizhou'),
 ('中山','广东','中山市|zs|zhongshan');

-- 3) 线路组: APP 独占 (一个组只能绑定一个 APP)
CREATE TABLE IF NOT EXISTS line_groups (
  id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  name        VARCHAR(64)  NOT NULL UNIQUE,            -- 线路组名, 如 "华东-电信"
  app_id      BIGINT UNSIGNED NULL,                    -- NULL=未分配; 非 NULL=被该 APP 独占
  province    VARCHAR(32)  NOT NULL DEFAULT '',        -- 覆盖省份 (空=全国)
  description VARCHAR(255) NOT NULL DEFAULT '',
  created_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_app (app_id)
) ENGINE=InnoDB;

-- 为已存在的节点分组自动生成线路组记录 (未分配)
INSERT IGNORE INTO line_groups (name, province, description)
  SELECT CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown')),
         '', 'auto-created from node group'
  FROM nodes GROUP BY CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown'));

-- 回填线路组的覆盖省份 (取组内节点出现最多的省份), 便于控制台展示
UPDATE line_groups g
  JOIN (SELECT CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown')) AS nm,
               MAX(NULLIF(province,'')) AS p
        FROM nodes GROUP BY nm) t
    ON t.nm = g.name
   SET g.province = IFNULL(t.p,'')
 WHERE g.province = '';

-- 4) app_group_bindings 增加 line_group_id (独占绑定)
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='app_group_bindings' AND COLUMN_NAME='line_group_id');
SET @sql := IF(@col=0,
  'ALTER TABLE app_group_bindings ADD COLUMN line_group_id BIGINT UNSIGNED NULL AFTER node_group',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- =====================================================================
-- v6: 中国大区调度 + 阿里云 GA 多端口 + 线路独占增强
-- =====================================================================

-- 5) nodes: 大区 + 节点角色
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='nodes' AND COLUMN_NAME='area');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN area VARCHAR(16) NOT NULL DEFAULT '''' AFTER region',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='nodes' AND COLUMN_NAME='node_role');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN node_role ENUM(''primary'',''default'',''backup'') NOT NULL DEFAULT ''primary'' AFTER is_default',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

UPDATE nodes SET node_role='default' WHERE is_default=1 AND node_role<>'default';

-- 6) 大区 - 省份映射 (内置七大地理分区)
CREATE TABLE IF NOT EXISTS cn_area_provinces (
  province VARCHAR(32) NOT NULL,
  area     VARCHAR(16) NOT NULL,
  PRIMARY KEY (province),
  INDEX idx_area (area)
) ENGINE=InnoDB;

INSERT IGNORE INTO cn_area_provinces (province, area) VALUES
 ('北京','华北'),('天津','华北'),('河北','华北'),('山西','华北'),('内蒙古','华北'),
 ('辽宁','东北'),('吉林','东北'),('黑龙江','东北'),
 ('上海','华东'),('江苏','华东'),('浙江','华东'),('安徽','华东'),
 ('福建','华东'),('江西','华东'),('山东','华东'),
 ('河南','华中'),('湖北','华中'),('湖南','华中'),
 ('广东','华南'),('广西','华南'),('海南','华南'),
 ('重庆','西南'),('四川','西南'),('贵州','西南'),('云南','西南'),('西藏','西南'),
 ('陕西','西北'),('甘肃','西北'),('青海','西北'),('宁夏','西北'),('新疆','西北'),
 ('香港','港澳台'),('澳门','港澳台'),('台湾','港澳台');

UPDATE nodes n JOIN cn_area_provinces p ON p.province = n.province
   SET n.area = p.area
 WHERE n.area = '';

-- 7) ga_endpoints: 覆盖大区
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='ga_endpoints' AND COLUMN_NAME='area');
SET @sql := IF(@col=0,
  'ALTER TABLE ga_endpoints ADD COLUMN area VARCHAR(16) NOT NULL DEFAULT '''' AFTER region',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- 8) ga_port_mappings: 一个 GA 入口的多个监听端口 -> 同一回源 SDK 节点
CREATE TABLE IF NOT EXISTS ga_port_mappings (
  id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  endpoint_id BIGINT UNSIGNED NOT NULL,
  service_id  VARCHAR(64)  NOT NULL DEFAULT '',
  protocol    ENUM('tcp','udp') NOT NULL DEFAULT 'tcp',
  listen_port INT UNSIGNED NOT NULL,
  enabled     TINYINT(1)   NOT NULL DEFAULT 1,
  created_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_endpoint_port (endpoint_id, protocol, listen_port),
  INDEX idx_endpoint (endpoint_id)
) ENGINE=InnoDB;

INSERT IGNORE INTO ga_port_mappings (endpoint_id, service_id, protocol, listen_port)
  SELECT id, '', 'tcp', tcp_port FROM ga_endpoints WHERE tcp_port > 0;
INSERT IGNORE INTO ga_port_mappings (endpoint_id, service_id, protocol, listen_port)
  SELECT id, '', 'udp', udp_port FROM ga_endpoints WHERE udp_port > 0;

-- 9) line_groups: 大区 + 主用 GA 入口 + 备用节点
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='line_groups' AND COLUMN_NAME='area');
SET @sql := IF(@col=0,
  'ALTER TABLE line_groups ADD COLUMN area VARCHAR(16) NOT NULL DEFAULT '''' AFTER province',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='line_groups' AND COLUMN_NAME='ga_endpoint_id');
SET @sql := IF(@col=0,
  'ALTER TABLE line_groups ADD COLUMN ga_endpoint_id BIGINT UNSIGNED NULL AFTER area',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA='gameshield' AND TABLE_NAME='line_groups' AND COLUMN_NAME='backup_node_id');
SET @sql := IF(@col=0,
  'ALTER TABLE line_groups ADD COLUMN backup_node_id BIGINT UNSIGNED NULL AFTER ga_endpoint_id',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

UPDATE line_groups g
  JOIN (SELECT CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown')) AS nm,
               MAX(NULLIF(area,'')) AS a
        FROM nodes GROUP BY nm) t
    ON t.nm = g.name
   SET g.area = IFNULL(t.a,'')
 WHERE g.area = '';

-- =====================================================================
-- v7: 全局异常通知 (Telegram) + 通知日志
-- =====================================================================
CREATE TABLE IF NOT EXISTS alert_settings (
  id         TINYINT UNSIGNED NOT NULL DEFAULT 1,
  enabled    TINYINT(1)  NOT NULL DEFAULT 0,
  bot_token  VARCHAR(128) NOT NULL DEFAULT '',
  chat_id    VARCHAR(64)  NOT NULL DEFAULT '',
  min_level  ENUM('info','warning','critical') NOT NULL DEFAULT 'info',
  types      TEXT,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (id)
) ENGINE=InnoDB;

INSERT IGNORE INTO alert_settings (id) VALUES (1);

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
