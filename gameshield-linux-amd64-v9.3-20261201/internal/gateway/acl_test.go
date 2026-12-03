package gateway

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gameshield/internal/geoip"
)

func TestACLManagerPolicies(t *testing.T) {
	dir := t.TempDir()
	csv := filepath.Join(dir, "geo.csv")
	if err := os.WriteFile(csv, []byte("1.2.3.0/24,CN\n8.8.8.0/24,US\n"), 0600); err != nil {
		t.Fatal(err)
	}
	geo, err := geoip.New(csv, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	m := NewACLManager(1, geo, testLogger(), nil)
	m.Update(PolicyPayload{
		Blacklist: []BlacklistEntry{{IPCIDR: "9.9.9.9", AppID: 0, Expire: time.Now().Add(time.Hour)}},
		CountryACL: []CountryRule{{
			AppID: 7, ServiceID: "battle", Mode: "deny",
			Countries: []string{"US"},
		}},
		CCPolicies: []CCRule{{
			AppID: 7, ServiceID: "battle", WindowSec: 60,
			MaxRequests: 2, Action: "reject",
		}},
	})
	ctx := context.Background()

	// 1. IP 黑名单
	if r := m.Check(ctx, "9.9.9.9", 7, "battle"); r.Allowed || r.Reason != "ip_blacklist" {
		t.Fatalf("blacklist failed: %+v", r)
	}
	// 2. 国家 ACL (US 被拒)
	r := m.Check(ctx, "8.8.9.1", 7, "battle") // 8.8.9.1 不在CIDR -> ZZ, 不应被国家规则拒
	if !r.Allowed {
		t.Fatalf("unexpected country deny: %+v", r)
	}
	// 8.8.8.8 在 US 段
	if r := m.Check(ctx, "8.8.8.8", 7, "battle"); r.Allowed || r.Reason != "country_denied" {
		t.Fatalf("country acl failed: %+v", r)
	}
	// 3. CC: 前2次放行, 第3次拒绝 (CN 来源避开国家规则)
	if r := m.Check(ctx, "1.2.3.10", 7, "battle"); !r.Allowed {
		t.Fatalf("cc first: %+v", r)
	}
	if r := m.Check(ctx, "1.2.3.10", 7, "battle"); !r.Allowed {
		t.Fatalf("cc second: %+v", r)
	}
	if r := m.Check(ctx, "1.2.3.10", 7, "battle"); r.Allowed || r.Reason != "cc_denied" {
		t.Fatalf("cc third: %+v", r)
	}
	// 4. 其他 APP 不受影响
	if r := m.Check(ctx, "1.2.3.10", 99, "battle"); !r.Allowed {
		t.Fatalf("other app affected: %+v", r)
	}
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
