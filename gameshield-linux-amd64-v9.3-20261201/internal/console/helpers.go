package console

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func toString(id int64) string { return strconv.FormatInt(id, 10) }

func timeNow() time.Time { return time.Now() }

func timeSinceMS(start time.Time) int64 { return time.Since(start).Milliseconds() }

// pathInt 解析路径参数为整数。
func pathInt(r *http.Request, name string) (int64, error) {
	v := r.PathValue(name)
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid %s", name)
	}
	return id, nil
}

// parseInt64 解析查询参数整数。
func parseInt64(v string) int64 {
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

func splitComma(s string) []string { return strings.Split(s, ",") }
func trimSpace(s string) string    { return strings.TrimSpace(s) }
func upper(s string) string        { return strings.ToUpper(s) }
