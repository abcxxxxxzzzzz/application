package goshield

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

func cryptoRandRead(b []byte) (int, error) { return rand.Read(b) }

// hmacSign HMAC-SHA256 签名 hex。
func hmacSign(secret, msg string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

// verifyScheduleSign 校验调度响应 Ed25519 签名。
// payload 为完整响应 JSON; 优先使用内层 signature 字段。
func verifyScheduleSign(payload []byte, signature, pubHex string) bool {
	pubBytes, err := hex.DecodeString(pubHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return false
	}
	var wrap struct {
		Payload   json.RawMessage `json:"payload"`
		Signature string          `json:"signature"`
	}
	if json.Unmarshal(payload, &wrap) != nil || len(wrap.Payload) == 0 {
		return false
	}
	sig, _ := hex.DecodeString(wrap.Signature)
	if len(sig) == 0 {
		sig, _ = hex.DecodeString(signature)
	}
	if len(sig) == 0 {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pubBytes), wrap.Payload, sig)
}
