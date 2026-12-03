//go:build !windows

package console

// 终端读密码: 关闭输入回显。

import (
	"bufio"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// termReadPassword 读一行输入并关闭回显。
// 关终端失败时退化为明文读取, 保证命令不会卡死。
func termReadPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, ioctlReadTermios)
	if err != nil {
		line, rerr := bufio.NewReader(os.Stdin).ReadString('\n')
		return strings.TrimRight(line, "\r\n"), rerr
	}
	noEcho := *old
	noEcho.Lflag &^= unix.ECHO
	noEcho.Lflag |= unix.ICANON | unix.ISIG
	noEcho.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, ioctlWriteTermios, &noEcho); err != nil {
		line, rerr := bufio.NewReader(os.Stdin).ReadString('\n')
		return strings.TrimRight(line, "\r\n"), rerr
	}
	defer func() { _ = unix.IoctlSetTermios(fd, ioctlWriteTermios, old) }()
	line, rerr := bufio.NewReader(os.Stdin).ReadString('\n')
	os.Stdout.WriteString("\n")
	return strings.TrimRight(line, "\r\n"), rerr
}
