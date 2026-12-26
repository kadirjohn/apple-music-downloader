package config

import (
	"net/netip"
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestTrustedProxiesAcceptBareAddressesAndCIDRs(t *testing.T) {
	t.Parallel()
	c, err := loadFrom(envOf(map[string]string{"PLATFORM_TRUSTED_PROXIES": "10.250.0.3, 172.16.0.0/12 ,::ffff:10.0.0.9"}))
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("10.250.0.3/32"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("10.0.0.9/32"),
	}
	if len(c.TrustedProxies) != len(want) {
		t.Fatalf("got %v, want %v", c.TrustedProxies, want)
	}
	for i := range want {
		if c.TrustedProxies[i] != want[i] {
			t.Fatalf("entry %d = %v, want %v", i, c.TrustedProxies[i], want[i])
		}
	}
}

// A typo must stop startup: silently dropping it would trust no proxy and put
// every visitor back behind one shared throttle identity.
func TestTrustedProxiesRejectMalformedEntry(t *testing.T) {
	t.Parallel()
	_, err := loadFrom(envOf(map[string]string{"PLATFORM_TRUSTED_PROXIES": "10.250.0.3,traefik"}))
	if err == nil || !strings.Contains(err.Error(), "PLATFORM_TRUSTED_PROXIES") {
		t.Fatalf("err = %v, want a PLATFORM_TRUSTED_PROXIES error", err)
	}
}
