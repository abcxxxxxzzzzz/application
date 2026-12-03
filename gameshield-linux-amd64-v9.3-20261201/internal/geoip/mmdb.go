package geoip

// 本地 mmdb 库支持 (MaxMind DB 格式)。
//
// 同一份代码兼容:
//   - GeoLite2-City.mmdb / GeoLite2-Country.mmdb  (MaxMind, 需免费注册下载)
//   - ip2location-lite DB11 的 .mmdb  (ip2location LITE, 免费)
//   - DB-IP Lite City / Country 的 .mmdb (CC-BY, 免费)
//
// 这些都是纯本地文件, 查询不产生任何网络请求, 适合高并发上量场景。

import (
	"fmt"
	"net"
	"strings"

	"github.com/oschwald/maxminddb-golang"
)

// mmdbRecord 兼容两套字段命名:
//
//	MaxMind:  country.iso_code / country.names / subdivisions[0].names / city.names
//	IP2Location: country_code / country_name / region / city (字符串)
//
// 用 any 接收, 避免两种库的类型冲突导致解码失败。
type mmdbRecord struct {
	Country           any         `maxminddb:"country"`
	RegisteredCountry any         `maxminddb:"registered_country"`
	Subdivisions      []mmdbNamed `maxminddb:"subdivisions"`
	City              any         `maxminddb:"city"`

	CountryCode string `maxminddb:"country_code"`
	CountryName string `maxminddb:"country_name"`
	Region      string `maxminddb:"region"`
}

type mmdbNamed struct {
	ISOCode string            `maxminddb:"iso_code"`
	Names   map[string]string `maxminddb:"names"`
}

type mmdbReader struct {
	path string
	db   *maxminddb.Reader
}

func (m *mmdbReader) Close() error { return m.db.Close() }

// Type 数据库类型, 如 GeoLite2-City / DB11-LITE。
func (m *mmdbReader) Type() string {
	if m.db.Metadata.DatabaseType != "" {
		return m.db.Metadata.DatabaseType
	}
	return "mmdb"
}

// loadMMDBFiles 加载逗号分隔的多个 mmdb 文件 (按顺序查找)。
func (r *Resolver) loadMMDBFiles(files string) error {
	for _, p := range strings.Split(files, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		db, err := maxminddb.Open(p)
		if err != nil {
			return fmt.Errorf("geoip: open mmdb %s: %w", p, err)
		}
		r.mmdbs = append(r.mmdbs, &mmdbReader{path: p, db: db})
	}
	return nil
}

// lookupMMDB 依次查询本地库, 命中即返回。
func (r *Resolver) lookupMMDB(ip net.IP) (Location, bool) {
	for _, m := range r.mmdbs {
		var rec mmdbRecord
		if err := m.db.Lookup(ip, &rec); err != nil {
			continue
		}
		loc := rec.location()
		if loc.Country == "" || loc.Country == Unknown {
			continue
		}
		return loc, true
	}
	return Location{}, false
}

// location 把 mmdb 记录转成统一结构。
func (rec *mmdbRecord) location() Location {
	loc := Location{Country: Unknown}
	if code := strings.ToUpper(strings.TrimSpace(rec.CountryCode)); code != "" {
		loc.Country = code
	}
	// MaxMind 结构
	if iso, _, _ := namedISO(rec.Country); iso != "" {
		loc.Country = strings.ToUpper(iso)
	}
	if loc.Country == Unknown {
		if iso, _, _ := namedISO(rec.RegisteredCountry); iso != "" {
			loc.Country = strings.ToUpper(iso)
		}
	}
	// 省/州: MaxMind 取 subdivisions 最后一级 (中国为省)
	if len(rec.Subdivisions) > 0 {
		sub := rec.Subdivisions[len(rec.Subdivisions)-1]
		loc.Province = pickName(sub.Names)
	}
	if loc.Province == "" && rec.Region != "" {
		loc.Province = rec.Region
	}
	// 城市
	loc.City = anyCity(rec.City)
	return loc
}

// namedISO 从 any 结构中取出 iso_code 与中英文名。
func namedISO(v any) (iso, zh, en string) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", "", ""
	}
	if s, ok := m["iso_code"].(string); ok {
		iso = s
	}
	if names, ok := m["names"].(map[string]any); ok {
		if s, ok := names["zh-CN"].(string); ok {
			zh = s
		}
		if zh == "" {
			if s, ok := names["zh"].(string); ok {
				zh = s
			}
		}
		if s, ok := names["en"].(string); ok {
			en = s
		}
	}
	return iso, zh, en
}

// pickName 中文名优先, 回退英文。
func pickName(names map[string]string) string {
	if names == nil {
		return ""
	}
	for _, k := range []string{"zh-CN", "zh", "en"} {
		if v := strings.TrimSpace(names[k]); v != "" {
			return v
		}
	}
	return ""
}

// anyCity 兼容 MaxMind 的 city.names 与 IP2Location 的 city 字符串。
func anyCity(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		if names, ok := t["names"].(map[string]any); ok {
			for _, k := range []string{"zh-CN", "zh", "en"} {
				if s, ok := names[k].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	return ""
}
