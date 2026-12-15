package httpconnector

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

var errIPNotAllowed = errors.New("target IP address is blocked by outbound policy")

var alwaysBlockedPrefixes = mustParsePrefixes(
	// IPv4 non-routable / special-purpose ranges
	"0.0.0.0/8",       // This network / unspecified
	"100.64.0.0/10",   // Shared Address Space (CGNAT, RFC 6598)
	"127.0.0.0/8",     // Loopback
	"169.254.0.0/16",  // Link-local & cloud metadata (169.254.169.254)
	"192.0.0.0/24",    // IETF Protocol Assignments
	"192.0.2.0/24",    // TEST-NET-1
	"198.18.0.0/15",   // Benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"224.0.0.0/4",     // Multicast
	"240.0.0.0/4",     // Reserved / Broadcast (includes 255.255.255.255/32)

	// IPv6 non-routable / special-purpose ranges
	"::/128",         // Unspecified
	"::1/128",        // Loopback
	"64:ff9b::/96",   // IPv4-IPv6 Translation (RFC 6052)
	"64:ff9b:1::/48", // Local-use IPv4-IPv6 Translation (RFC 8215)
	"100::/64",       // Discard-Only (RFC 6666)
	"2001::/23",      // IETF Protocol Assignments
	"2001:db8::/32",  // Documentation
	"fe80::/10",      // Link-local
	"fec0::/10",      // Deprecated site-local
	"ff00::/8",       // Multicast
)

var privatePrefixes = mustParsePrefixes(
	"10.0.0.0/8",     // RFC 1918
	"172.16.0.0/12",  // RFC 1918
	"192.168.0.0/16", // RFC 1918
	"fc00::/7",       // Unique Local IPv6 (RFC 4193)
)

func mustParsePrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, s := range cidrs {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			panic(fmt.Sprintf("invalid hardcoded CIDR %q: %v", s, err))
		}
		out = append(out, p)
	}
	return out
}

// ValidateIP enforces the explicit outbound CIDR blocklist after normalizing IPv4-mapped IPv6 addresses.
// When allowPrivate is true (strictly for ALURJET_DEV_PRIVATE_ORIGIN), RFC 1918 and IPv6 ULA are permitted,
// while loopback, link-local, metadata, CGNAT, multicast, and reserved ranges remain blocked.
func ValidateIP(ip net.IP, allowPrivate bool) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok || !addr.IsValid() {
		return errIPNotAllowed
	}
	// Normalize IPv4-mapped IPv6 (e.g. ::ffff:127.0.0.1 -> 127.0.0.1) before classification.
	addr = addr.Unmap()

	for _, prefix := range alwaysBlockedPrefixes {
		if prefix.Contains(addr) {
			return errIPNotAllowed
		}
	}
	if !allowPrivate {
		for _, prefix := range privatePrefixes {
			if prefix.Contains(addr) {
				return errIPNotAllowed
			}
		}
	}
	return nil
}

// DialControl returns a net.Dialer.Control hook that validates the resolved socket IP before connect.
func DialControl(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errIPNotAllowed
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return errIPNotAllowed
		}
		return ValidateIP(ip, allowPrivate)
	}
}
