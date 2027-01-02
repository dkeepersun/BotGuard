// Package clientip resolves the caller address, trusting X-Forwarded-For
// only when the hop that added it is an explicitly configured proxy.
package clientip

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
)

type Resolver struct {
	trusted []netip.Prefix
	// warned is the Unix time of the last untrusted-proxy warning.
	warned atomic.Int64
	// Warn reports a likely missing trusted proxy; nil logs it.
	Warn func(peer netip.Addr)
}

// New takes the trusted proxies as CIDRs or single addresses. An entry may
// hold several separated by commas, or nothing, so a list can come from one
// environment variable.
func New(cidrs []string) (*Resolver, error) {
	r := &Resolver{}
	for _, c := range strings.Split(strings.Join(cidrs, ","), ",") {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			a, aerr := netip.ParseAddr(c)
			if aerr != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", c, err)
			}
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		r.trusted = append(r.trusted, p.Masked())
	}
	return r, nil
}

const warnEvery = 10 * 60 // seconds

// untrusted notes a forwarded request from a private or loopback peer that is
// not a trusted proxy. That is nearly always a reverse proxy missing from the
// configuration, which makes every visitor share the proxy's address and its
// rate limits. Public peers are left out: anyone can send the header.
func (r *Resolver) untrusted(peer netip.Addr) {
	if !peer.IsLoopback() && !peer.IsPrivate() {
		return
	}
	now, last := time.Now().Unix(), r.warned.Load()
	if now-last < warnEvery || !r.warned.CompareAndSwap(last, now) {
		return
	}
	if r.Warn != nil {
		r.Warn(peer)
		return
	}
	logx.Errorf("X-Forwarded-For from %s ignored: not in TrustedProxies, so all visitors behind it share one IP and its rate limits (BOTGUARD_TRUSTED_PROXIES)", peer)
}

func (r *Resolver) isTrusted(a netip.Addr) bool {
	for _, p := range r.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func peerAddr(remoteAddr string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// IsTrustedPeer reports whether the immediate TCP peer (req.RemoteAddr) is in
// the configured TrustedProxies list. Proxy-injected headers such as TLS
// fingerprints must only be read when this holds.
func (r *Resolver) IsTrustedPeer(req *http.Request) bool {
	if r == nil || req == nil {
		return false
	}
	addr, ok := peerAddr(req.RemoteAddr)
	return ok && r.isTrusted(addr)
}

// Resolve walks X-Forwarded-For from the right and returns the first
// address not owned by a trusted proxy.
func (r *Resolver) Resolve(req *http.Request) netip.Addr {
	addr, ok := peerAddr(req.RemoteAddr)
	if !ok {
		return netip.Addr{}
	}
	if !r.isTrusted(addr) {
		if req.Header.Get("X-Forwarded-For") != "" {
			r.untrusted(addr)
		}
		return addr
	}
	hops := strings.Split(strings.Join(req.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			// A malformed hop means we cannot trust anything to its left.
			return addr
		}
		hop = hop.Unmap()
		if !r.isTrusted(hop) {
			return hop
		}
		addr = hop
	}
	return addr
}

// Prefix is a coarser group than Bucket: IPv4 /24 and IPv6 /48, roughly
// what one customer, data centre rack or tunnel broker allocation holds.
// Limits on it make many addresses from one network cost like one.
func Prefix(a netip.Addr) string {
	if !a.IsValid() {
		return "unknown"
	}
	a = a.Unmap()
	bits := 24
	if a.Is6() {
		bits = 48
	}
	p, _ := a.Prefix(bits)
	return p.String()
}

// Bucket groups IPv6 clients by /64 so rotating within one allocation does
// not reset rate limits.
func Bucket(a netip.Addr) string {
	if !a.IsValid() {
		return "unknown"
	}
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}
