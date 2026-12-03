package goshield

import (
	"net"
	"time"
)

// dialTimeout 兼容包装 (便于单测替换)。
func dialTimeout(network, ip string, port int, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout(network, net.JoinHostPort(ip, itoa(port)), timeout)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
