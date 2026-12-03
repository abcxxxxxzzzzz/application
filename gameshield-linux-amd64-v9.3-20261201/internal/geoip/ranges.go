package geoip

// 本地 CIDR 表: 加载后合并成「有序区间 + 前缀最大 end」,
// 单次查询 O(log n) 二分 + 少量回溯, 支持几十万行级别 (ip2location LITE 全量约 50 万行)。

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
)

type ipRange struct {
	start, end uint32
	country    string
	city       string
	province   string
}

// ipToUint32 IPv4 -> uint32。
func ipToUint32(ip net.IP) uint32 {
	v4 := ip.To4()
	if v4 == nil {
		return 0
	}
	return binary.BigEndian.Uint32(v4)
}

// loadCIDRFiles 加载逗号分隔的多个 CSV 文件并建索引。
func (r *Resolver) loadCIDRFiles(files string) error {
	for _, p := range strings.Split(files, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if err := r.loadCIDRFile(p); err != nil {
			return err
		}
	}
	r.buildIndex()
	return nil
}

// loadCIDRFile 加载 CSV: cidr,country[,city,province]
func (r *Resolver) loadCIDRFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // 文件不存在属于可选配置
		}
		return fmt.Errorf("geoip: open %s: %w", path, err)
	}
	defer f.Close()

	// 字符串去重: 省份/城市大量重复, 去重后内存可降一个数量级
	intern := make(map[string]string, 1024)
	keep := func(s string) string {
		if s == "" {
			return ""
		}
		if v, ok := intern[s]; ok {
			return v
		}
		intern[s] = s
		return s
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		// 兼容 Excel/记事本导出的 UTF-8 BOM 与 CRLF
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		_, n, err := net.ParseCIDR(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		first, last := cidrBounds(n)
		country := strings.ToUpper(strings.TrimSpace(parts[1]))
		city, province := "", ""
		if len(parts) >= 3 {
			city = strings.TrimSpace(parts[2])
		}
		if len(parts) >= 4 {
			province = strings.TrimSpace(parts[3])
		}
		r.ranges = append(r.ranges, ipRange{
			start: first, end: last,
			country: keep(country), city: keep(city), province: keep(province),
		})
	}
	return sc.Err()
}

// cidrBounds 计算 CIDR 的首末 IPv4 地址 (IPv6 返回 0,0 并被跳过)。
func cidrBounds(n *net.IPNet) (uint32, uint32) {
	base := n.IP.To4()
	if base == nil {
		return 0, 0
	}
	first := binary.BigEndian.Uint32(base)
	ones, bits := n.Mask.Size()
	if bits != 32 {
		return 0, 0
	}
	size := uint32(1) << uint(32-ones)
	if ones == 0 {
		size = 0
	}
	return first, first + size - 1
}

// buildIndex 排序并构建前缀最大 end (处理嵌套/重叠网段)。
func (r *Resolver) buildIndex() {
	if len(r.ranges) == 0 {
		return
	}
	out := r.ranges[:0]
	for _, e := range r.ranges {
		if e.end >= e.start {
			out = append(out, e)
		}
	}
	r.ranges = out
	// start 升序; 同 start 时 end 降序, 让大网段优先被命中
	sort.SliceStable(r.ranges, func(i, j int) bool {
		if r.ranges[i].start != r.ranges[j].start {
			return r.ranges[i].start < r.ranges[j].start
		}
		return r.ranges[i].end > r.ranges[j].end
	})
	r.prefixMax = make([]uint32, len(r.ranges))
	var maxEnd uint32
	for i, e := range r.ranges {
		if e.end > maxEnd {
			maxEnd = e.end
		}
		r.prefixMax[i] = maxEnd
	}
}

// lookupRange 二分查找包含 ip 的网段。
func (r *Resolver) lookupRange(ip uint32) (ipRange, bool) {
	n := len(r.ranges)
	if n == 0 {
		return ipRange{}, false
	}
	// 最后一个 start <= ip 的下标
	idx := sort.Search(n, func(i int) bool { return r.ranges[i].start > ip }) - 1
	for i := idx; i >= 0; i-- {
		if r.ranges[i].end >= ip {
			return r.ranges[i], true
		}
		// 前缀最大 end 都小于 ip, 说明更早的网段不可能包含它
		if r.prefixMax[i] < ip {
			break
		}
	}
	return ipRange{}, false
}
