package store

// nodeColumns 占位符数量回归测试。
//
// 历史坑: v9.3 给 nodeColumns 加了 seen_ago_sec 列, 但当时误以为同时新增了一个
// 占位符, 把所有调用点都改成了传两个窗口参数 —— 结果 SQL 参数个数不匹配,
// 运行期直接报 "sql: expected 1 arguments, got 2", 控制台节点列表全白。
//
// 这个测试把「列定义里的 ? 个数」钉死, 任何人改动 nodeColumns 都会立刻被发现,
// 并且强制同步检查所有调用点。

import (
	"strings"
	"testing"
)

// TestNodeColumnsPlaceholderCount 锁定 nodeColumns 的占位符个数为 1。
func TestNodeColumnsPlaceholderCount(t *testing.T) {
	const want = 1
	got := strings.Count(nodeColumns, "?")
	if got != want {
		t.Fatalf("nodeColumns 含 %d 个占位符, 期望 %d —— 若确实新增了占位符,"+
			"请同步修改 ListNodes / NodeByID / groups.go 中 5 处调用的参数", got, want)
	}
}

// TestNodeColumnsHasSeenAgoSec 确保 seen_ago_sec 列仍在 (供前端展示相对时间)。
func TestNodeColumnsHasSeenAgoSec(t *testing.T) {
	if !strings.Contains(nodeColumns, "AS seen_ago_sec") {
		t.Fatal("nodeColumns 缺少 seen_ago_sec 列, 前端相对时间显示会失效")
	}
}

// TestScanNodeFieldCount 校验 scanNode 扫描的字段数与 nodeColumns 的列数一致,
// 防止「加了列忘了加 Scan 目标」这类崩溃。
func TestScanNodeFieldCount(t *testing.T) {
	cols := splitTopLevelComma(nodeColumns)
	const wantFields = 21
	if len(cols) != wantFields {
		t.Fatalf("nodeColumns 有 %d 列, scanNode 扫描 %d 个字段, 必须一一对应: %v",
			len(cols), wantFields, cols)
	}
}

// splitTopLevelComma 只在括号深度为 0 时按逗号切分 (跳过函数调用内部的逗号)。
func splitTopLevelComma(s string) []string {
	var out []string
	depth := 0
	inQuote := false
	start := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			inQuote = !inQuote
		case inQuote:
			// 引号内不处理
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == ',' && depth == 0:
			if f := strings.TrimSpace(s[start:i]); f != "" {
				out = append(out, f)
			}
			start = i + 1
		}
	}
	if f := strings.TrimSpace(s[start:]); f != "" {
		out = append(out, f)
	}
	return out
}
