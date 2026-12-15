// Package netguard keeps the URLs written inside a certificate from turning
// the caller's process into a way into its own network (SSRF).
//
// The Authority Information Access URL of a certificate is chosen by whoever
// issued it, and a self-signed certificate is issued by whoever holds it. A
// service that signs with certificates its users upload would otherwise fetch
// any address one of them writes there: 169.254.169.254, the database at
// 10.20.30.40, a port on localhost. Control refuses those on every connection,
// after DNS, so a public-looking name that resolves to a private address is
// caught too.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ErrNotPublic is returned when a destination is not a public internet address.
var ErrNotPublic = errors.New("destination is not a public internet address")

// nonPublic lists the ranges that are not reachable as ordinary hosts on the
// internet (RFC 6890 and the IANA special-purpose registries), plus the IPv6
// ranges that carry an IPv4 address inside (NAT64, 6to4, Teredo), which could
// smuggle a private one past a check that only looks at IPv6.
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("10.0.0.0/8"),      // private
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local, cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // private (Docker's default bridges)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay anycast
	netip.MustParsePrefix("192.168.0.0/16"),  // private
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, broadcast
	netip.MustParsePrefix("::/128"),          // unspecified
	netip.MustParsePrefix("::1/128"),         // loopback
	netip.MustParsePrefix("::/96"),           // IPv4-compatible (deprecated): ::10.0.0.1 carries a private IPv4
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("100::/64"),        // discard-only
	netip.MustParsePrefix("2001::/23"),       // IETF protocol assignments, Teredo
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4
	netip.MustParsePrefix("fc00::/7"),        // unique local
	netip.MustParsePrefix("fe80::/10"),       // link-local
	netip.MustParsePrefix("fec0::/10"),       // site-local (deprecated, still routed internally)
	netip.MustParsePrefix("ff00::/8"),        // multicast
}

// IsPublic reports whether addr is an ordinary internet address: valid, with
// no zone, and outside every non-public range. An IPv4-mapped IPv6 address is
// judged by the IPv4 address it carries.
func IsPublic(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// Control returns a net.Dialer Control function that refuses to connect to an
// address allow rejects. The dialer calls it with the resolved address of
// every connection attempt, so DNS cannot route around it.
func Control(allow func(netip.Addr) bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("netguard: %w", err)
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("netguard: dialing %q: %w", address, err)
		}
		if !allow(ip) {
			return fmt.Errorf("netguard: %s: %w", ip, ErrNotPublic)
		}
		return nil
	}
}
