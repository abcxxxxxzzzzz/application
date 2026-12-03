-- =====================================================================
-- GameShield v5 -> v6 增量迁移
--   1) 中国大区调度: nodes.area / nodes.node_role, cn_area_provinces 映射表
--   2) 阿里云 GA 多端口: ga_port_mappings (多个监听端口 -> 同一回源 SDK 节点)
--   3) 线路独占: line_groups.area / ga_endpoint_id / backup_node_id
-- 全部语句幂等, 可重复执行。
-- =====================================================================

-- ---------------------------------------------------------------------
-- 1. nodes: 大区 + 节点角色
--    node_role: primary=大区主节点(GA 回源/直连), default=默认兜底, backup=备用(仅主线路异常时启用)
-- ---------------------------------------------------------------------
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='nodes' AND COLUMN_NAME='area');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN area VARCHAR(16) NOT NULL DEFAULT '''' AFTER region',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='nodes' AND COLUMN_NAME='node_role');
SET @sql := IF(@col=0,
  'ALTER TABLE nodes ADD COLUMN node_role ENUM(''primary'',''default'',''backup'') NOT NULL DEFAULT ''primary'' AFTER is_default',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- 历史数据: 原 is_default=1 的节点迁移为 default 角色
UPDATE nodes SET node_role='default' WHERE is_default=1 AND node_role<>'default';

-- 回填大区: 按省份映射 (迁移脚本内置一份, 与 Go 常量保持一致)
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

-- ---------------------------------------------------------------------
-- 2. ga_endpoints: 覆盖大区 (GA 入口按大区下发)
-- ---------------------------------------------------------------------
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='ga_endpoints' AND COLUMN_NAME='area');
SET @sql := IF(@col=0,
  'ALTER TABLE ga_endpoints ADD COLUMN area VARCHAR(16) NOT NULL DEFAULT '''' AFTER region',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- ---------------------------------------------------------------------
-- 3. ga_port_mappings: 一个 GA 入口的多个监听端口, 全部回源到同一 SDK 节点
--    service_id 对应转发规则; 留空表示该端口对任意业务可用
-- ---------------------------------------------------------------------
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

-- 历史数据: 把已有 GA 入口的 tcp_port/udp_port 迁移为端口映射 (service_id 留空=通配)
INSERT IGNORE INTO ga_port_mappings (endpoint_id, service_id, protocol, listen_port)
  SELECT id, '', 'tcp', tcp_port FROM ga_endpoints WHERE tcp_port > 0;
INSERT IGNORE INTO ga_port_mappings (endpoint_id, service_id, protocol, listen_port)
  SELECT id, '', 'udp', udp_port FROM ga_endpoints WHERE udp_port > 0;

-- ---------------------------------------------------------------------
-- 4. line_groups: 大区 + 主用 GA 入口 + 备用节点
-- ---------------------------------------------------------------------
SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='line_groups' AND COLUMN_NAME='area');
SET @sql := IF(@col=0,
  'ALTER TABLE line_groups ADD COLUMN area VARCHAR(16) NOT NULL DEFAULT '''' AFTER province',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='line_groups' AND COLUMN_NAME='ga_endpoint_id');
SET @sql := IF(@col=0,
  'ALTER TABLE line_groups ADD COLUMN ga_endpoint_id BIGINT UNSIGNED NULL AFTER area',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col := (SELECT COUNT(*) FROM information_schema.COLUMNS
  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='line_groups' AND COLUMN_NAME='backup_node_id');
SET @sql := IF(@col=0,
  'ALTER TABLE line_groups ADD COLUMN backup_node_id BIGINT UNSIGNED NULL AFTER ga_endpoint_id',
  'SELECT 1');
PREPARE stmt FROM @sql; EXECUTE stmt; DEALLOCATE PREPARE stmt;

-- 回填线路组大区 (取组内节点出现的大区)
UPDATE line_groups g
  JOIN (SELECT CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown')) AS nm,
               MAX(NULLIF(area,'')) AS a
        FROM nodes GROUP BY nm) t
    ON t.nm = g.name
   SET g.area = IFNULL(t.a,'')
 WHERE g.area = '';
