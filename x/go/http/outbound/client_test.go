// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package outbound_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http/outbound"
	. "github.com/synnaxlabs/x/testutil"
)

// serve starts a plain HTTP server, which listens on a loopback address.
func serve(handler http.HandlerFunc) *url.URL {
	GinkgoHelper()
	s := httptest.NewUnstartedServer(handler)
	s.Config.SetKeepAlivesEnabled(false)
	s.Start()
	DeferCleanup(s.Close)
	return MustSucceed(url.Parse(s.URL))
}

// direct sends every request without a proxy, whatever the environment sets.
func direct(*http.Request) (*url.URL, error) { return nil, nil }

func newClient(cfg outbound.ClientConfig) *http.Client {
	GinkgoHelper()
	if cfg.Proxy == nil {
		cfg.Proxy = direct
	}
	return MustSucceed(outbound.NewClient(cfg))
}

// get returns the body that c reads at u. An empty token sends no Authorization header.
func get(ctx context.Context, c *http.Client, u, token string) (string, error) {
	GinkgoHelper()
	req := MustSucceed(http.NewRequestWithContext(ctx, http.MethodGet, u, nil))
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { Expect(res.Body.Close()).To(Succeed()) }()
	b, err := io.ReadAll(res.Body)
	return string(b), err
}

var _ = Describe("Client", func() {
	hello := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		MustSucceed(io.WriteString(w, "hello"))
	})

	Describe("Config", func() {
		DescribeTable("Should refuse a bound that is not positive",
			func(cfg outbound.ClientConfig, msg string) {
				Expect(outbound.NewClient(cfg)).Error().
					To(MatchError(ContainSubstring(msg)))
			},
			Entry("timeout", outbound.ClientConfig{Timeout: -1}, "timeout"),
			Entry("max bytes", outbound.ClientConfig{MaxBytes: -1}, "max_bytes"),
			Entry(
				"max redirects",
				outbound.ClientConfig{MaxRedirects: -1},
				"max_redirects",
			),
		)
		It("Should need a proxy function", func() {
			Expect(outbound.ClientConfig{}.Validate()).
				To(MatchError(ContainSubstring("proxy: must be non-nil")))
		})
	})

	Describe("Addresses", func() {
		It("Should reach a trusted origin on a private address", func(ctx SpecContext) {
			u := serve(hello)
			c := newClient(outbound.ClientConfig{Trusted: []*url.URL{u}})
			Expect(get(ctx, c, u.String(), "")).To(Equal("hello"))
		})
		It("Should trust one port of a host, not the others", func(ctx SpecContext) {
			trusted, other := serve(hello), serve(hello)
			c := newClient(outbound.ClientConfig{Trusted: []*url.URL{trusted}})
			other.Scheme = "https"
			Expect(get(ctx, c, other.String(), "")).Error().
				To(MatchError(ContainSubstring("request refused")))
		})
		It("Should refuse a name that resolves to a private address", func(
			ctx SpecContext,
		) {
			c := newClient(outbound.ClientConfig{})
			Expect(get(ctx, c, "https://localhost:"+serve(hello).Port(), "")).Error().
				To(SatisfyAll(
					MatchError(ContainSubstring("request refused")),
					MatchError(ContainSubstring("is not a public address")),
				))
		})
		It("Should refuse plain HTTP to an origin that is not trusted with it", func(
			ctx SpecContext,
		) {
			secure := serve(hello)
			plain := *secure
			secure.Scheme = "https"
			c := newClient(outbound.ClientConfig{Trusted: []*url.URL{secure}})
			Expect(get(ctx, c, plain.String(), "")).Error().To(SatisfyAll(
				MatchError(ContainSubstring("request refused")),
				MatchError(ContainSubstring("does not use HTTPS")),
			))
		})

		// The client asks for a proxy only for a request that it lets through.
		var (
			errAsked = errors.New("asked the proxy")
			proxied  *http.Client
		)
		BeforeEach(func() {
			proxied = newClient(outbound.ClientConfig{
				Proxy: func(*http.Request) (*url.URL, error) { return nil, errAsked },
			})
		})
		DescribeTable("Should let a public address through",
			func(ctx SpecContext, host string) {
				Expect(get(ctx, proxied, "https://"+host+"/", "")).Error().
					To(MatchError(errAsked))
			},
			Entry("IPv4", "8.8.8.8"),
			Entry("IPv6", "[2606:4700:4700::1111]"),
			Entry("IPv4 through an IPv6 network", "[64:ff9b::808:808]"),
			Entry("a name", "example.com"),
		)
		DescribeTable("Should refuse an address that is not public",
			func(ctx SpecContext, host string) {
				Expect(
					get(ctx, proxied, "https://"+host+"/", ""),
				).Error().
					To(SatisfyAll(
						MatchError(ContainSubstring("request refused")),
						MatchError(ContainSubstring("is not a public address")),
					))
			},
			Entry("loopback", "127.0.0.1"),
			Entry("private 10", "10.0.0.1"),
			Entry("private 172", "172.16.0.1"),
			Entry("private 192", "192.168.1.1"),
			Entry("link-local, where clouds serve metadata", "169.254.169.254"),
			Entry("shared", "100.64.0.1"),
			Entry("unspecified", "0.0.0.0"),
			Entry("this network", "0.1.2.3"),
			Entry("protocol assignments", "192.0.0.1"),
			Entry("benchmark", "198.18.0.1"),
			Entry("documentation", "203.0.113.1"),
			Entry("multicast", "224.0.0.1"),
			Entry("reserved", "240.0.0.1"),
			Entry("broadcast", "255.255.255.255"),
			Entry("IPv6 loopback", "[::1]"),
			Entry("IPv6 unspecified", "[::]"),
			Entry("IPv6 link-local", "[fe80::1]"),
			Entry("IPv6 unique local", "[fd00::1]"),
			Entry("IPv6 multicast", "[ff02::1]"),
			Entry("IPv6 documentation", "[2001:db8::1]"),
			Entry("loopback mapped to IPv6", "[::ffff:127.0.0.1]"),
			Entry("loopback compatible with IPv6", "[::127.0.0.1]"),
			Entry("private through an IPv6 network", "[64:ff9b::a00:1]"),
			Entry("private in a 6to4 address", "[2002:a00:1::]"),
			Entry("Teredo", "[2001:0:a00:1::]"),
		)
	})

	It("Should send a request through the proxy", func(ctx SpecContext) {
		target := serve(hello)
		proxied := make(chan string, 1)
		proxy := serve(func(w http.ResponseWriter, r *http.Request) {
			proxied <- r.URL.String()
			hello(w, r)
		})
		c := newClient(outbound.ClientConfig{
			Trusted: []*url.URL{target},
			Proxy:   http.ProxyURL(proxy),
		})
		Expect(get(ctx, c, target.String()+"/a", "")).To(Equal("hello"))
		Expect(proxied).To(Receive(Equal(target.String() + "/a")))
	})

	Describe("Redirects", func() {
		It("Should refuse a redirect to a private address", func(ctx SpecContext) {
			u := serve(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "https://169.254.169.254/", http.StatusFound)
			})
			c := newClient(outbound.ClientConfig{Trusted: []*url.URL{u}})
			Expect(get(ctx, c, u.String(), "")).Error().
				To(MatchError(ContainSubstring("request refused")))
		})
		It("Should follow only as many as it allows", func(ctx SpecContext) {
			u := serve(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/end" {
					hello(w, r)
					return
				}
				next := strings.TrimPrefix(r.URL.Path, "/x")
				if next == "" {
					next = "/end"
				}
				http.Redirect(w, r, next, http.StatusFound)
			})
			c := newClient(outbound.ClientConfig{Trusted: []*url.URL{u}})
			Expect(get(ctx, c, u.String()+"/x/x/x", "")).To(Equal("hello"))
			Expect(get(ctx, c, u.String()+"/x/x/x/x", "")).Error().To(SatisfyAll(
				MatchError(ContainSubstring("request refused")),
				MatchError(ContainSubstring("over 3 redirects")),
			))
		})
		It("Should keep the token at one origin", func(ctx SpecContext) {
			tokens := make(chan string, 1)
			end := func(w http.ResponseWriter, r *http.Request) {
				tokens <- r.Header.Get("Authorization")
				hello(w, r)
			}
			other := serve(end)
			u := serve(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/same":
					http.Redirect(w, r, "/end", http.StatusFound)
				case "/other":
					http.Redirect(w, r, other.String(), http.StatusFound)
				default:
					end(w, r)
				}
			})
			c := newClient(outbound.ClientConfig{Trusted: []*url.URL{u, other}})
			Expect(get(ctx, c, u.String()+"/same", "Bearer t")).To(Equal("hello"))
			Expect(tokens).To(Receive(Equal("Bearer t")))
			// The two servers differ only in their port, which the standard client
			// does not compare.
			Expect(get(ctx, c, u.String()+"/other", "Bearer t")).To(Equal("hello"))
			Expect(tokens).To(Receive(BeEmpty()))
		})
	})

	Describe("Bounds", func() {
		It("Should refuse a body over the limit", func(ctx SpecContext) {
			u := serve(hello)
			at := newClient(outbound.ClientConfig{
				Trusted: []*url.URL{u}, MaxBytes: 5,
			})
			Expect(get(ctx, at, u.String(), "")).To(Equal("hello"))
			over := newClient(outbound.ClientConfig{
				Trusted: []*url.URL{u}, MaxBytes: 4,
			})
			var tooLarge *http.MaxBytesError
			_, err := get(ctx, over, u.String(), "")
			Expect(errors.As(err, &tooLarge)).To(BeTrue())
		})
		It("Should stop a server that never answers", func(ctx SpecContext) {
			u := serve(func(_ http.ResponseWriter, r *http.Request) {
				<-r.Context().Done()
			})
			c := newClient(outbound.ClientConfig{
				Trusted: []*url.URL{u}, Timeout: 20 * time.Millisecond,
			})
			Expect(get(ctx, c, u.String(), "")).Error().
				To(MatchError(context.DeadlineExceeded))
		})
	})
})

var _ = Describe("Origin", func() {
	DescribeTable("Should write one form for each server",
		func(raw, origin string) {
			Expect(outbound.Origin(MustSucceed(url.Parse(raw)))).To(Equal(origin))
		},
		Entry("HTTPS port", "https://a.com/x?y", "https://a.com:443"),
		Entry("HTTP port", "http://a.com", "http://a.com:80"),
		Entry("own port", "https://a.com:8443", "https://a.com:8443"),
		Entry("letter case", "HTTPS://A.com", "https://a.com:443"),
		Entry("IPv6", "https://[::1]", "https://[::1]:443"),
	)
})
