//go:build windows

package console

// 离线改密: Windows 下不做终端回显控制, 明文读一行。
// 生产环境建议直接用 -new-password 参数传入。

import (
	"bufio"
	"os"
	"strings"
)

// termReadPassword 读一行输入 (Windows 下不回显处理, 用 -new-password 传值更稳妥)。
func termReadPassword() (string, error) {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimRight(line, "\r\n"), err
}
