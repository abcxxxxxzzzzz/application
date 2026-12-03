//go:build !windows

package console

// ioctl 常量: Linux 用 TCGETS/TCSETS, macOS/BSD 用 TIOCGETA/TIOCSETA。

import "golang.org/x/sys/unix"

const (
	ioctlReadTermios  = unix.TCGETS
	ioctlWriteTermios = unix.TCSETS
)
