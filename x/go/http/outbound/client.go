// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package outbound makes HTTP clients for URLs that come from outside, such as a
// picture address in a login. A client reaches only public addresses, so such a URL
// cannot make the caller read a service on its own network.
package outbound

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// errRefused is the cause of the error for a request that breaks a rule of the client.
var errRefused = errors.New("request refused")

// ClientConfig is the configuration for a client.
type ClientConfig struct {
	// Trusted are the origins that a request can reach at any address, private ones
	// included. Only the scheme, host, and port of each one count. Plain HTTP reaches
	// only an origin that is trusted with the http scheme.
	//
	// [OPTIONAL] - Defaults to none.
	Trusted []*url.URL
	// Proxy returns the proxy of a request, or nil for none. The client cannot see the
	// address that a proxy connects to, so for a proxied request it refuses only a URL
	// that names a private address itself.
	//
	// [OPTIONAL] - Defaults to http.ProxyFromEnvironment.
	Proxy func(*http.Request) (*url.URL, error)
	// Timeout bounds a request, from the first connection to the end of its body.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	Timeout time.Duration
	// MaxBytes bounds the body of each response.
	//
	// [OPTIONAL] - Defaults to 5 MB.
	MaxBytes int64
	// MaxRedirects bounds the redirects that a request follows.
	//
	// [OPTIONAL] - Defaults to 3.
	MaxRedirects int
}

var _ config.Config[ClientConfig] = ClientConfig{}

// Override implements config.Config.
func (c ClientConfig) Override(other ClientConfig) ClientConfig {
	c.Trusted = override.Slice(c.Trusted, other.Trusted)
	c.Proxy = override.Nil(c.Proxy, other.Proxy)
	c.Timeout = override.Numeric(c.Timeout, other.Timeout)
	c.MaxBytes = override.Numeric(c.MaxBytes, other.MaxBytes)
	c.MaxRedirects = override.Numeric(c.MaxRedirects, other.MaxRedirects)
	return c
}

// Validate implements config.Config.
func (c ClientConfig) Validate() error {
	v := validate.New()
	v.NotNil("proxy", c.Proxy)
	v.Positive("timeout", c.Timeout)
	v.Positive("max_bytes", c.MaxBytes)
	v.Positive("max_redirects", c.MaxRedirects)
	return v.Error()
}

// NewClient returns an HTTP client that refuses a request or a redirect to an address
// that is not public, and one over plain HTTP. It checks each address after the name
// resolves, so a name that changes its address cannot pass. The client sends an
// Authorization header only to the origin of the first request. It keeps no connection
// open between requests.
func NewClient(cfgs ...ClientConfig) (*http.Client, error) {
	cfg, err := config.New(ClientConfig{
		Proxy:        http.ProxyFromEnvironment,
		Timeout:      10 * time.Second,
		MaxBytes:     5_000_000,
		MaxRedirects: 3,
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	g := guard{
		cfg:       cfg,
		origins:   make(set.Set[string], len(cfg.Trusted)),
		addresses: make(set.Set[string], len(cfg.Trusted)),
	}
	for _, u := range cfg.Trusted {
		g.origins.Add(Origin(u))
		g.addresses.Add(address(u))
	}
	return &http.Client{
		Timeout:       cfg.Timeout,
		Transport:     g,
		CheckRedirect: g.checkRedirect,
	}, nil
}

// Origin returns the scheme, host, and port of u in one form, so two URLs of one server
// compare equal whether or not they name the default port.
func Origin(u *url.URL) string { return strings.ToLower(u.Scheme) + "://" + address(u) }

// address returns the host and port of u.
func address(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if strings.EqualFold(u.Scheme, "http") {
			port = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// guard applies the rules of a client.
type guard struct {
	cfg       ClientConfig
	origins   set.Set[string]
	addresses set.Set[string]
}

func (g guard) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > g.cfg.MaxRedirects {
		return errors.Wrapf(errRefused, "over %d redirects", g.cfg.MaxRedirects)
	}
	// The standard client keeps the header for a subdomain of the first host.
	if Origin(req.URL) != Origin(via[0].URL) {
		req.Header.Del("Authorization")
	}
	return nil
}

// RoundTrip implements http.RoundTripper.
func (g guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := g.check(req.URL); err != nil {
		return nil, err
	}
	proxy, err := g.cfg.Proxy(req)
	if err != nil {
		return nil, err
	}
	// A client serves few requests, so each one gets its own transport, which then
	// knows whether it dials the proxy or the host of the URL.
	transport := &http.Transport{
		Proxy:             http.ProxyURL(proxy),
		DisableKeepAlives: true,
		DialContext: (&net.Dialer{
			Control: func(_, addr string, _ syscall.RawConn) error {
				if proxy != nil || g.addresses.Contains(address(req.URL)) {
					return nil
				}
				return checkAddress(addr)
			},
		}).DialContext,
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	res.Body = http.MaxBytesReader(nil, res.Body, g.cfg.MaxBytes)
	return res, nil
}

// check refuses u for what the URL itself says.
func (g guard) check(u *url.URL) error {
	if g.origins.Contains(Origin(u)) {
		return nil
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.Wrapf(errRefused, "the address %s does not use HTTPS", Origin(u))
	}
	if g.addresses.Contains(address(u)) {
		return nil
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !public(ip) {
		return errors.Wrapf(errRefused, "the address %s is not public", ip)
	}
	return nil
}

// checkAddress refuses the resolved address addr, a host and port, unless it is public.
func checkAddress(addr string) error {
	resolved, err := netip.ParseAddrPort(addr)
	if err != nil {
		return errors.Wrapf(errRefused, "cannot read the address %q", addr)
	}
	if !public(resolved.Addr()) {
		return errors.Wrapf(errRefused, "the address %s is not public", resolved.Addr())
	}
	return nil
}

var (
	// reserved are the IPv4 blocks that no public host uses and that netip has no
	// method for.
	reserved = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
	// global is the only block that public IPv6 hosts use.
	global = netip.MustParsePrefix("2000::/3")
	// tunnels are the blocks in global that carry an IPv4 address or name no host.
	tunnels = []netip.Prefix{
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
	}
	// translated is the block that a network with only IPv6 reaches IPv4 hosts through.
	// Its last 4 bytes are the IPv4 address.
	translated = netip.MustParsePrefix("64:ff9b::/96")
)

// public reports whether ip is a unicast address on the public internet.
func public(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if translated.Contains(ip) {
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	if ip.Is4() {
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !contains(reserved, ip)
	}
	return global.Contains(ip) && !contains(tunnels, ip)
}

func contains(blocks []netip.Prefix, ip netip.Addr) bool {
	for _, b := range blocks {
		if b.Contains(ip) {
			return true
		}
	}
	return false
}
