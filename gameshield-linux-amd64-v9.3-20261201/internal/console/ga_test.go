package console

// GA 端口映射校验: 端口必须是数字、协议只能 tcp/udp、同协议端口不可重复。

import (
	"testing"

	"gameshield/internal/store"
)

func TestValidateGAPortsOK(t *testing.T) {
	g := &store.GAEndpoint{Ports: []store.GAPortMapping{
		{ServiceID: " login ", Protocol: "TCP", ListenPort: 7001},
		{ServiceID: "battle", Protocol: "udp", ListenPort: 7002},
		{Protocol: "", ListenPort: 7003}, // 空协议默认 tcp
	}}
	if err := validateGAPorts(g); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if g.Ports[0].ServiceID != "login" {
		t.Errorf("业务标识应去掉首尾空格: %q", g.Ports[0].ServiceID)
	}
	if g.Ports[0].Protocol != "tcp" || g.Ports[2].Protocol != "tcp" {
		t.Errorf("协议应归一化为小写 tcp: %+v", g.Ports)
	}
	if g.TCPPort != 7001 || g.UDPPort != 7002 {
		t.Errorf("兼容字段回填错误 tcp=%d udp=%d", g.TCPPort, g.UDPPort)
	}
}

func TestValidateGAPortsSingleProtocol(t *testing.T) {
	// 只有 UDP: tcp_port 也要有值, 否则 NOT NULL 列写入失败
	g := &store.GAEndpoint{Ports: []store.GAPortMapping{{Protocol: "udp", ListenPort: 7002}}}
	if err := validateGAPorts(g); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if g.UDPPort != 7002 || g.TCPPort == 0 {
		t.Errorf("tcp=%d udp=%d", g.TCPPort, g.UDPPort)
	}
}

func TestValidateGAPortsErrors(t *testing.T) {
	cases := []struct {
		name  string
		ports []store.GAPortMapping
	}{
		{"端口为0", []store.GAPortMapping{{ListenPort: 0}}},
		{"端口超范围", []store.GAPortMapping{{ListenPort: 70000}}},
		{"负数端口", []store.GAPortMapping{{ListenPort: -1}}},
		{"协议非法", []store.GAPortMapping{{ListenPort: 7001, Protocol: "icmp"}}},
		{"协议非法2", []store.GAPortMapping{{ListenPort: 7001, Protocol: "tcp/udp"}}},
		{"同协议重复", []store.GAPortMapping{
			{ListenPort: 7001, Protocol: "tcp"},
			{ListenPort: 7001, Protocol: "tcp"},
		}},
		{"业务标识过长", []store.GAPortMapping{{ListenPort: 7001, ServiceID: string(make([]byte, 70))}}},
	}
	for _, c := range cases {
		g := &store.GAEndpoint{Ports: c.ports}
		if err := validateGAPorts(g); err == nil {
			t.Errorf("%s: 应该报错", c.name)
		}
	}
}

// 不同协议的相同端口号是合法的 (7001/tcp + 7001/udp)
func TestValidateGAPortsSamePortDifferentProto(t *testing.T) {
	g := &store.GAEndpoint{Ports: []store.GAPortMapping{
		{ListenPort: 7001, Protocol: "tcp"},
		{ListenPort: 7001, Protocol: "udp"},
	}}
	if err := validateGAPorts(g); err != nil {
		t.Fatalf("不同协议同端口应允许: %v", err)
	}
}

func TestValidateGAPortsLegacyFields(t *testing.T) {
	// 不传端口映射时, 沿用旧的 tcp_port/udp_port
	if err := validateGAPorts(&store.GAEndpoint{TCPPort: 9001, UDPPort: 9002}); err != nil {
		t.Fatalf("旧字段应兼容: %v", err)
	}
	// 两个都没填则拒绝
	if err := validateGAPorts(&store.GAEndpoint{}); err == nil {
		t.Error("无端口应报错")
	}
}
