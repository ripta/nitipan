package broker

import (
	"net/netip"
	"testing"
)

type sourceTest struct {
	Name string

	Remote    string
	Forwarded []string

	// Want is the address counted, and empty for one that did not parse.
	Want string
}

var trustedRanges = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8:ffff::/48"),
	netip.MustParsePrefix("203.0.113.9/32")}

var sourceTests = []sourceTest{
	{Name: "no header", Remote: "10.0.0.1:5000", Want: "10.0.0.1"},
	{Name: "the header of an untrusted connection is ignored", Remote: "192.0.2.1:5000", Forwarded: []string{"198.51.100.1"}, Want: "192.0.2.1"},
	{Name: "the rightmost untrusted entry", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1, 198.51.100.2"}, Want: "198.51.100.2"},
	{Name: "trusted entries are skipped", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1,203.0.113.9 , 10.2.2.2"}, Want: "198.51.100.1"},
	{Name: "several lines are read in order", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1", "198.51.100.2, 10.2.2.2", "10.3.3.3"}, Want: "198.51.100.2"},
	{Name: "an entry with a port", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1:40000"}, Want: "198.51.100.1"},
	{Name: "a bracketed IPv6 entry", Remote: "10.0.0.1:5000", Forwarded: []string{"[2001:db8::1]"}, Want: "2001:db8::1"},
	{Name: "a bracketed IPv6 entry with a port", Remote: "10.0.0.1:5000", Forwarded: []string{"[2001:db8::1]:443"}, Want: "2001:db8::1"},
	{Name: "a bare IPv6 entry", Remote: "[2001:db8:ffff::2]:5000", Forwarded: []string{"2001:db8::1"}, Want: "2001:db8::1"},
	{Name: "a zone is dropped", Remote: "10.0.0.1:5000", Forwarded: []string{"fe80::1%en0"}, Want: "fe80::1"},
	{Name: "a mapped connection matches an IPv4 range", Remote: "[::ffff:10.0.0.1]:5000", Forwarded: []string{"198.51.100.1"}, Want: "198.51.100.1"},
	{Name: "a mapped entry reads as IPv4 and may be trusted", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1, ::ffff:10.2.2.2"}, Want: "198.51.100.1"},
	{Name: "an entry that does not parse counts as the proxy", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1, unknown"}, Want: "10.0.0.1"},
	{Name: "it ends the search behind a trusted entry too", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1, unknown, 10.2.2.2"}, Want: "10.0.0.1"},
	{Name: "an empty entry does not parse", Remote: "10.0.0.1:5000", Forwarded: []string{"198.51.100.1,"}, Want: "10.0.0.1"},
	{Name: "a bracketed IPv4 does not parse", Remote: "10.0.0.1:5000", Forwarded: []string{"[198.51.100.1]"}, Want: "10.0.0.1"},
	{Name: "every entry trusted", Remote: "10.0.0.1:5000", Forwarded: []string{"10.2.2.2"}, Want: "10.0.0.1"},
	{Name: "a connection address that does not parse", Remote: "pipe", Forwarded: []string{"198.51.100.1"}},
}

// TestTheSourceAddressComesFromTheRightmostUntrustedEntry catches a header a client can use to pick
// its own source: one read from an untrusted connection, read from the left, or read past an entry that
// does not parse.
func TestTheSourceAddressComesFromTheRightmostUntrustedEntry(t *testing.T) {
	for _, test := range sourceTests {
		t.Run(test.Name, func(t *testing.T) {
			var want netip.Addr
			if test.Want != "" {
				want = netip.MustParseAddr(test.Want)
			}

			if got := sourceAddress(test.Remote, test.Forwarded, trustedRanges); got != want {
				t.Errorf("sourceAddress = %v, want %v", got, want)
			}
		})
	}
}

type sourceKeyTest struct {
	Name string

	A, B string
	Same bool
}

var sourceKeyTests = []sourceKeyTest{
	{Name: "one IPv6 /64", A: "[2001:db8:1:2::1]:1", B: "[2001:db8:1:2:ffff:ffff:ffff:ffff]:2", Same: true},
	{Name: "two IPv6 /64s", A: "[2001:db8:1:2::1]:1", B: "[2001:db8:1:3::1]:1"},
	{Name: "two IPv4 addresses", A: "192.0.2.1:1", B: "192.0.2.2:1"},
	{Name: "two ports of one address", A: "192.0.2.1:1", B: "192.0.2.1:2", Same: true},
	{Name: "an IPv4 address and its mapped form", A: "192.0.2.1:1", B: "[::ffff:192.0.2.1]:1", Same: true},
	{Name: "two mapped addresses are not one /64", A: "[::ffff:192.0.2.1]:1", B: "[::ffff:192.0.2.2]:1"},
}

// TestIPv6SourcesCountByPrefix catches a limit for each IPv6 address, which one host's /64 would make
// no limit at all, and a mapped IPv4 address masked as IPv6, which would make every one a single source.
func TestIPv6SourcesCountByPrefix(t *testing.T) {
	for _, test := range sourceKeyTests {
		t.Run(test.Name, func(t *testing.T) {
			a, b := sourceKey(sourceAddress(test.A, nil, nil)), sourceKey(sourceAddress(test.B, nil, nil))

			if (a == b) != test.Same {
				t.Errorf("%s counts as %v and %s as %v", test.A, a, test.B, b)
			}
		})
	}
}
