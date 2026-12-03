// Package services — 检测任务日志
// 每个任务类型单独一个日志文件：logs/<target_type>.log
// 日志行格式：2026-11-10 23:02:25 | example.com
// 日志文件只记录本轮被检测的目标名；详细结果（状态码/剩余天数/说明）在 check_results 表
package services

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"enterprise-admin/config"
)

var (
	logFileMu  sync.Mutex
	logDirOnce sync.Once
	logDirVal  string
)

func taskLogDir() string {
	logDirOnce.Do(func() {
		logDirVal = config.Load().TaskLogDir
		if logDirVal == "" {
			logDirVal = "./logs"
		}
	})
	return logDirVal
}

// TaskLogFile 返回某个任务类型对应的日志文件路径
func TaskLogFile(taskType string) string {
	return filepath.Join(taskLogDir(), taskType+".log")
}

// WriteTaskLog 把域名列表追加写入对应日志文件，并同步打印到标准输出
func WriteTaskLog(taskType string, domains []string) error {
	logFileMu.Lock()
	defer logFileMu.Unlock()

	dir := taskLogDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	path := TaskLogFile(taskType)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	ts := time.Now().Format("2006-01-02 15:04:05")
	for _, d := range domains {
		if _, err := f.WriteString(fmt.Sprintf("%s | %s\n", ts, d)); err != nil {
			return err
		}
		log.Printf("[TASK:%s] %s", taskType, d)
	}
	return nil
}

// CleanTaskLogFiles 清理任务日志文件中 cutoff 之前的行。
// 返回处理的文件数、删除的行数；与 WriteTaskLog 共用锁，避免清理时并发写入。
// 无法解析时间戳的行（如手工追加的内容）会原样保留，避免误删。
func CleanTaskLogFiles(cutoff time.Time) (int, int, error) {
	logFileMu.Lock()
	defer logFileMu.Unlock()

	dir := taskLogDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}

	files, removed := 0, 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return files, removed, err
		}
		kept := make([]string, 0)
		for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			if line == "" {
				continue
			}
			if len(line) < 19 {
				kept = append(kept, line)
				continue
			}
			ts, err := time.ParseInLocation("2006-01-02 15:04:05", line[:19], time.Local)
			if err != nil {
				kept = append(kept, line)
				continue
			}
			if ts.Before(cutoff) {
				removed++
				continue
			}
			kept = append(kept, line)
		}
		content := ""
		if len(kept) > 0 {
			content = strings.Join(kept, "\n") + "\n"
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			return files, removed, err
		}
		files++
	}
	return files, removed, nil
}
