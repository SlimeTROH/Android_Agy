package protocol

import "testing"

func TestRelayLinkRoundTrip(t *testing.T) {
	link := RelayLink{PublicURL: "https://203.0.113.42:8787", TLSPin: "sha256/base+64=", EnrollmentKey: "fixture & key"}
	decoded, err := ParseRelayLink(link.String())
	if err != nil || decoded != link {
		t.Fatalf("relay link round-trip: %+v, %v", decoded, err)
	}
	if link, err := ParseRelayLink(" https://example.com/ "); err != nil || link.PublicURL != "https://example.com" {
		t.Fatalf("plain origin: %+v, %v", link, err)
	}
	for _, invalid := range []string{
		"https://user@example.com", "https://example.com/ws/host", "https://example.com?foo",
		"agy-relay://v1?url=https://example.com&url=https://example.org", "agy-relay://v2?url=https://example.com",
	} {
		if _, err := ParseRelayLink(invalid); err == nil {
			t.Errorf("accepted invalid relay link %q", invalid)
		}
	}
}
