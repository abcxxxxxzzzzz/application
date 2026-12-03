// geoip-check: 本地 IP 库自检工具。
//
// 用来验证「IP 库是否真的落在本机、能否正确解析出省份」,
// 不依赖控制中心与数据库, 可在服务器上直接跑。
//
// 用法:
//
//	# 查看库概况
//	./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb
//	./bin/geoip-check -csv deploy/geoip_city.csv
//
//	# 验证若干 IP (可重复 -ip)
//	./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb -ip 113.108.1.1 -ip 8.8.8.8
//
//	# 对比三方结果 (可选, 仅用于核对)
//	./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb -url "http://ip-api.com/json/{ip}?lang=zh-CN" -ip 1.2.3.4
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"gameshield/internal/geoip"
	"gameshield/internal/store"
)

type multiFlag []string

func (m *multiFlag) String() string     { return fmt.Sprint(*m) }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var ips multiFlag
	mmdb := flag.String("mmdb", "", "本地 mmdb 文件 (可逗号分隔多个)")
	csvFile := flag.String("csv", "", "本地 CIDR CSV (可逗号分隔多个)")
	url := flag.String("url", "", "三方查询地址, 留空表示只用本地库")
	timeout := flag.Duration("timeout", 2*time.Second, "单次三方请求超时")
	flag.Var(&ips, "ip", "待验证的 IP, 可重复")
	flag.Parse()

	r, err := geoip.NewWithOptions(geoip.Options{
		CIDRFile: *csvFile, MMDBFile: *mmdb, APIURL: *url, APITimeout: *timeout,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载 IP 库失败: %v\n", err)
		os.Exit(1)
	}
	defer r.Close()

	st := r.Stats()
	fmt.Printf("本地 CIDR 区间: %d\n", st.CIDRRanges)
	fmt.Printf("本地 mmdb 文件: %d (%s)\n", st.MMDBFiles, st.MMDBType)
	fmt.Printf("三方接口: %s\n", st.APIMode)
	if st.CIDRRanges == 0 && st.MMDBFiles == 0 {
		fmt.Println("\n⚠️  未加载任何本地库: 所有解析都会走三方接口, 上量后必然被限速。")
		fmt.Println("   请下载 GeoLite2-City.mmdb (或 ip2location LITE mmdb) 并配置 geoip_mmdb_file。")
	} else if st.MMDBFiles == 0 && st.CIDRRanges < 1000 {
		fmt.Println("\n⚠️  本地只有示例数据 (<1000 个网段), 生产环境请配置 geoip_mmdb_file 使用完整 IP 库,")
		fmt.Println("   否则绝大多数 IP 仍会落到三方接口。")
	}
	if len(ips) == 0 {
		return
	}

	fmt.Println()
	for _, ip := range ips {
		start := time.Now()
		loc := r.Lookup(context.Background(), ip)
		province := store.NormalizeProvince(loc.Province)
		area := store.AreaForProvince(province)
		if area == "" {
			area = store.AreaDefault + "（兜底）"
		}
		fmt.Printf("%-16s %-3s %-10s %-10s %-8s [%s, %v]\n",
			ip, loc.Country, province, loc.City, area, loc.Source, time.Since(start).Round(time.Microsecond))
	}
}
