package auth

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

const headerForwardedFor = "X-Forwarded-For"

// TrustedProxies are the proxies in front of a service. X-Forwarded-For is read only past them; without any, the
// caller is the address of the connection.
type TrustedProxies struct {
	prefixes []netip.Prefix
}

// ParseTrustedProxies reads CIDRs or single addresses.
func ParseTrustedProxies(values []string) (TrustedProxies, error) {
	var out TrustedProxies
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "/") {
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return TrustedProxies{}, fmt.Errorf("%q is not an address or a CIDR", raw)
			}
			out.prefixes = append(out.prefixes, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return TrustedProxies{}, fmt.Errorf("%q is not an address or a CIDR", raw)
		}
		out.prefixes = append(out.prefixes, prefix.Masked())
	}
	return out, nil
}

func (p TrustedProxies) isTrusted(addr netip.Addr) bool {
	for _, prefix := range p.prefixes {
		if prefix.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}

// ReadClientIP walks X-Forwarded-For from the right while the hop is a trusted proxy, and answers the first one
// that is not.
func (p TrustedProxies) ReadClientIP(r *http.Request) string {
	host := readPeer(r)
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	client := peer.Unmap()
	if !p.isTrusted(client) {
		return client.String()
	}
	hops := strings.Split(strings.Join(r.Header.Values(headerForwardedFor), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		client = hop.Unmap()
		if !p.isTrusted(client) {
			break
		}
	}
	return client.String()
}

func readPeer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (v *Verifier) readClientIP(r *http.Request) string {
	if v.proxies != nil {
		return v.proxies.ReadClientIP(r)
	}
	return readLastForwarded(r)
}

func readLastForwarded(r *http.Request) string {
	if forwarded := r.Header.Values(headerForwardedFor); len(forwarded) > 0 {
		last := forwarded[len(forwarded)-1]
		if i := strings.LastIndexByte(last, ','); i >= 0 {
			last = last[i+1:]
		}
		if ip := strings.TrimSpace(last); ip != "" {
			return ip
		}
	}
	return readPeer(r)
}

type clientIPKey struct{}

func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey{}, ip)
}

// ReadClientIP answers the address the middleware read for this request, for the client_ip of an audit fact. It is
// empty outside a request. It is a record, never a reason to let a request in (ADR 01).
func ReadClientIP(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}
