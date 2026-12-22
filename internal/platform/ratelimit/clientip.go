package ratelimit

import (
	"net/http"
	"net/netip"
	"strings"
)

// HeaderForwardedFor is the header in which reverse proxies append the
// address they received a request from.
const HeaderForwardedFor = "X-Forwarded-For"

// ClientAddr returns the address a request came from. The connecting
// address is used unless it is one of the trusted proxies. Then
// X-Forwarded-For is read from right to left, skipping trusted proxies, and
// the first address that is not one is the client. Entries to the left of it
// were written by the client itself and are never believed.
//
// If the header is missing or malformed, the last trusted address is
// returned: everyone behind that proxy then shares one limit, which is
// stricter, never looser.
func ClientAddr(r *http.Request, trusted []netip.Prefix) netip.Addr {
	addr, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		// net/http always sets RemoteAddr as host:port; tests may not.
		a, _ := netip.ParseAddr(r.RemoteAddr)

		return a.Unmap()
	}

	client := addr.Addr().Unmap()
	if !isTrusted(client, trusted) {
		return client
	}

	hops := forwardedFor(r)
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return client
		}

		client = hop.Unmap()
		if !isTrusted(client, trusted) {
			return client
		}
	}

	return client
}

// forwardedFor returns the X-Forwarded-For entries, in order, across every
// copy of the header.
func forwardedFor(r *http.Request) []string {
	var hops []string

	for _, v := range r.Header.Values(HeaderForwardedFor) {
		hops = append(hops, strings.Split(v, ",")...)
	}

	return hops
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}

	return false
}
