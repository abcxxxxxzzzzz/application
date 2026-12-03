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
