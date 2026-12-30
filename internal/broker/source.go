package broker

import (
	"net/netip"
	"slices"
	"strings"
)

// headerForwardedFor is the header a proxy appends the address of its own client to.
const headerForwardedFor = "X-Forwarded-For"

// ipv6SourceBits is the prefix an IPv6 source is counted by. One host is routinely given a whole /64,
// so a limit for each address would limit nothing.
const ipv6SourceBits = 64

// sourceAddress returns the address a request counts against. It feeds the rate limits only and never
// decides authorization, since anything inside a trusted range can set the header.
//
// A connection from outside the trusted ranges counts as itself, and its header is ignored. From inside
// them, the rightmost forwarded address that is not itself a trusted proxy counts. Every entry to its
// left was written by whoever that address is, and proves nothing.
//
// An entry that does not parse ends the search, and the connection's address counts. Skipping it would
// reach an entry the client wrote, and let the client pick its own source.
func sourceAddress(remote string, forwarded []string, trusted []netip.Prefix) netip.Addr {
	conn, _ := parseHop(remote)

	if !trustedHop(conn, trusted) {
		return conn
	}

	var hops []string
	for _, line := range forwarded {
		hops = append(hops, strings.Split(line, ",")...)
	}

	for _, hop := range slices.Backward(hops) {
		addr, ok := parseHop(strings.TrimSpace(hop))

		switch {
		case !ok:
			return conn
		case !trustedHop(addr, trusted):
			return addr
		}
	}

	return conn
}

// parseHop reads one address, bare or with a port, with an IPv6 address in brackets or not. An IPv4
// address mapped into IPv6 reads as IPv4, and a zone is dropped.
func parseHop(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		var ap netip.AddrPort

		ap, err = netip.ParseAddrPort(s)
		addr = ap.Addr()
	}

	if inner, open := strings.CutPrefix(s, "["); err != nil && open {
		if inner, closed := strings.CutSuffix(inner, "]"); closed {
			if addr, err = netip.ParseAddr(inner); err == nil && !addr.Is6() {
				return netip.Addr{}, false
			}
		}
	}

	if err != nil {
		return netip.Addr{}, false
	}

	return addr.Unmap().WithZone(""), true
}

func trustedHop(addr netip.Addr, trusted []netip.Prefix) bool {
	return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// sourceKey is what the per-source limit counts addr as. An address that did not parse is the zero
// Addr, so all such requests share one bucket.
func sourceKey(addr netip.Addr) netip.Addr {
	if !addr.Is6() {
		return addr
	}

	p, err := addr.Prefix(ipv6SourceBits)
	if err != nil {
		return addr
	}

	return p.Addr()
}
