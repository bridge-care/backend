package config

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestTrustedProxies(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("APP_ENV", "test")
	t.Setenv("DATABASE_URL", "postgres://test/db")
	t.Setenv("NATS_URL", "nats://127.0.0.1:28486")
	t.Setenv("PAYMENT_GRPC_ADDR", "")
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_FROM_NAME", "")
	t.Setenv("SMTP_FROM_EMAIL", "")

	for _, value := range []string{"", "10.0.0.1,2001:db8::/32", "invalid", "0.0.0.0/0", "::/0"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", value)
			monolith := Load()
			standalone, err := LoadService("notification", "28489")
			var want []netip.Prefix
			switch value {
			case "10.0.0.1,2001:db8::/32":
				want = []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32"), netip.MustParsePrefix("2001:db8::/32")}
			case "":
			default:
				for _, got := range []error{monolith.Validate(), err} {
					if got == nil || !strings.Contains(got.Error(), "TRUSTED_PROXIES") {
						t.Errorf("expected TRUSTED_PROXIES error, got %v", got)
					}
				}
				return
			}
			if err != nil || monolith.Validate() != nil {
				t.Fatalf("valid config rejected: monolith=%v, standalone=%v", monolith.Validate(), err)
			}
			for _, cfg := range []*Config{monolith, standalone} {
				if !slices.Equal(cfg.TrustedProxies, want) {
					t.Errorf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
				}
			}
		})
	}
}
