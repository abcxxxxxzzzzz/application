package protocol

import (
	"io"
	"testing"
	"time"
)

func TestHandshakeRoundtrip(t *testing.T) {
	secrets := map[string]string{
		"0123456789abcdef0123456789abcdef": "s1",
	}
	hs := BuildHandshake("0123456789abcdef0123456789abcdef", "s1", time.Now().Unix(), 42)
	if len(hs) != HandshakeLen {
		t.Fatalf("handshake length = %d, want %d", len(hs), HandshakeLen)
	}
	key, err := VerifyHandshake(hs, secrets)
	if err != nil || key == "" {
		t.Fatalf("verify failed: %v", err)
	}
	// 错误密钥应拒绝
	if _, err := VerifyHandshake(hs, map[string]string{"x": "y"}); err == nil {
		t.Fatal("expected bad signature error")
	}
	// 篡改应拒绝
	hs2 := append([]byte{}, hs...)
	hs2[5] ^= 0xFF
	if _, err := VerifyHandshake(hs2, secrets); err == nil {
		t.Fatal("expected tamper rejection")
	}
}

func TestValidateTimestamp(t *testing.T) {
	hs := BuildHandshake("k", "s", time.Now().Add(-10*time.Second).Unix(), 1)
	if err := ValidateTimestamp(hs, 30*time.Second); err != nil {
		t.Fatalf("fresh ts rejected: %v", err)
	}
	hsOld := BuildHandshake("k", "s", time.Now().Add(-120*time.Second).Unix(), 1)
	if err := ValidateTimestamp(hsOld, 30*time.Second); err == nil {
		t.Fatal("stale ts accepted")
	}
}

func TestReplayCache(t *testing.T) {
	c := NewReplayCache(5)
	if !c.Check(12345) {
		t.Fatal("first check should pass")
	}
	if c.Check(12345) {
		t.Fatal("duplicate nonce should be rejected")
	}
	if !c.Check(12346) {
		t.Fatal("different nonce should pass")
	}
}

func TestFrameRoundtrip(t *testing.T) {
	r, w := io.Pipe()
	go func() {
		err := WriteFrame(w, "battle")
		_ = w.Close()
		if err != nil {
			t.Error(err)
		}
	}()
	sid, err := ReadFrame(r)
	if err != nil || sid != "battle" {
		t.Fatalf("got %q, %v", sid, err)
	}
}

// pipe 供帧测试使用的简单内存读写器
