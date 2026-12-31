// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"context"
	"net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Server", func() {
	Describe("Addresses", func() {
		It("Should keep the configured host and resolve a port bound on 0", func() {
			s := run(server.Config{
				Security:  server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{{Address: localhost}},
				Branches: []server.Branch{
					&server.SecureHTTPBranch{},
				},
			})
			Expect(s.Addresses()).To(HaveLen(1))
			addr := s.Addresses()[0]
			Expect(addr.Host).To(Equal("localhost"))
			Expect(*addr.Port).ToNot(BeZero())
			Expect(MustSucceed(net.Dial("tcp", xnet.HostPort(addr, 0))).Close()).
				To(Succeed())
		})
		It(
			"Should bind every interface and bracket the host for an IPv6 address",
			func() {
				s := run(server.Config{
					Security: server.SecurityConfig{Insecure: new(true)},
					Listeners: []server.Listener{{
						Address: xnet.Address{Host: "::1", Port: new(uint16(0))},
					}},
				})
				addr := s.Addresses()[0]
				Expect(addr.Host).To(Equal("::1"))
				Expect(xnet.HostPort(addr, 0)).To(Equal("[::1]:" + port(addr)))
				Expect(MustSucceed(net.Dial("tcp", onLoopback(addr))).Close()).
					To(Succeed())
			},
		)
	})
	Describe("Validate", func() {
		It("Should reject a listener with no port", func(ctx SpecContext) {
			Expect(server.Open(ctx, server.Config{
				Security: server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{
					{Address: xnet.Address{Host: "localhost"}},
				},
			})).Error().To(MatchError(ContainSubstring("address.port: a listener requires a port")))
		})
		It("Should reject a listener with no host", func(ctx SpecContext) {
			Expect(server.Open(ctx, server.Config{
				Security: server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{{
					Address: xnet.Address{Port: new(uint16(0))},
				}},
			})).Error().To(MatchError(ContainSubstring("address.host")))
		})
	})
	It("Should end a Branch that parks in Accept when the run ends", func(
		ctx SpecContext,
	) {
		_, stop := start(server.Config{
			Security:  server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{Address: localhost}},
			Branches:  []server.Branch{&stuckBranch{}},
		})
		stop(ctx)
	})
	It("Should let each Branch close the listener that the Branches share", func(
		ctx SpecContext,
	) {
		branches := []*closingBranch{newClosingBranch("a"), newClosingBranch("b")}
		_, stop := start(server.Config{
			Security:  server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{Address: localhost}},
			Branches:  []server.Branch{branches[0], branches[1]},
		})
		for _, b := range branches {
			Eventually(b.serving).Should(BeClosed())
		}
		stop(ctx)
		for _, b := range branches {
			Expect(b.closeErr).ToNot(HaveOccurred())
		}
	})
	It("Should stop the Branches at the same time", func(ctx SpecContext) {
		a, b := make(chan struct{}), make(chan struct{})
		branches := []*meetingBranch{
			{stopping: a, other: b},
			{stopping: b, other: a},
		}
		_, stop := start(server.Config{
			Security:  server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{Address: localhost}},
			Branches:  []server.Branch{branches[0], branches[1]},
		})
		stop(ctx)
		Expect(branches[0].met).To(BeTrue())
		Expect(branches[1].met).To(BeTrue())
	}, SpecTimeout(10*time.Second))
	It("Should end the run when a Branch fails", func(ctx SpecContext) {
		s := MustOpenContext(server.Open(ctx, server.Config{
			Security:  server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{Address: localhost}},
			Branches:  []server.Branch{&stuckBranch{}, failingBranch{}},
		}))
		Expect(s.Run(ctx)).To(MatchError(errBranchFailed))
	})
	Describe("Lifetime", func() {
		var cfg server.Config
		BeforeEach(func() {
			cfg = server.Config{
				Security:  server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{{Address: localhost}},
				Branches:  []server.Branch{&server.SecureHTTPBranch{}},
			}
		})
		It("Should not open without a listener", func(ctx SpecContext) {
			Expect(server.Open(ctx, server.Config{})).Error().
				To(MatchError(ContainSubstring("listeners")))
		})
		It("Should not close while it runs", func(ctx SpecContext) {
			s := run(cfg)
			Expect(s.Close(ctx)).To(MatchError(ContainSubstring("while Run runs")))
		})
		It("Should not run twice", func(ctx SpecContext) {
			s := run(cfg)
			Expect(s.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should release the sockets of a Server that never ran", func(
			ctx SpecContext,
		) {
			s := MustSucceed(server.Open(ctx, cfg))
			Expect(s.Close(ctx)).To(Succeed())
			Expect(s.Run(ctx)).To(MatchError(ContainSubstring("after close")))
			lis := MustSucceed(net.Listen("tcp", xnet.HostPort(s.Addresses()[0], 0)))
			Expect(lis.Close()).To(Succeed())
		})
	})
})

// closingBranch closes its listener on Stop, as an http.Server does on Shutdown.
type closingBranch struct {
	key      string
	serving  chan struct{}
	lis      net.Listener
	closeErr error
}

var _ server.Branch = (*closingBranch)(nil)

func newClosingBranch(key string) *closingBranch {
	return &closingBranch{key: key, serving: make(chan struct{})}
}

func (b *closingBranch) Key() string { return b.key }

func (*closingBranch) Routing() server.BranchRouting {
	return server.BranchRouting{
		Policy:   server.RoutingPolicyServeAlwaysPreferSecure,
		Matchers: []cmux.Matcher{cmux.Any()},
	}
}

func (*closingBranch) Init(server.BranchContext) {}

func (b *closingBranch) Serve(_ context.Context, bc server.BranchContext) error {
	b.lis = bc.Lis
	close(b.serving)
	_, err := bc.Lis.Accept()
	return err
}

func (b *closingBranch) Stop(context.Context) { b.closeErr = b.lis.Close() }

// stuckBranch parks in Accept and never closes its listener. Only the Server can free
// it.
type stuckBranch struct{}

var _ server.Branch = (*stuckBranch)(nil)

func (*stuckBranch) Key() string { return "stuck" }

func (*stuckBranch) Routing() server.BranchRouting {
	return server.BranchRouting{
		Policy:   server.RoutingPolicyServeAlwaysPreferSecure,
		Matchers: []cmux.Matcher{cmux.Any()},
	}
}

func (*stuckBranch) Init(server.BranchContext) {}

func (*stuckBranch) Serve(_ context.Context, bc server.BranchContext) error {
	for {
		conn, err := bc.Lis.Accept()
		if err != nil {
			return err
		}
		if err = conn.Close(); err != nil {
			return err
		}
	}
}

func (*stuckBranch) Stop(context.Context) {}

// meetingBranch waits in Stop until the Stop of another Branch starts.
type meetingBranch struct {
	stuckBranch
	stopping chan<- struct{}
	other    <-chan struct{}
	met      bool
}

var _ server.Branch = (*meetingBranch)(nil)

func (b *meetingBranch) Stop(ctx context.Context) {
	close(b.stopping)
	select {
	case <-b.other:
		b.met = true
	case <-ctx.Done():
	}
}

var errBranchFailed = errors.New("branch failed")

// failingBranch fails as soon as it serves.
type failingBranch struct{}

var _ server.Branch = failingBranch{}

func (failingBranch) Key() string { return "failing" }

func (failingBranch) Routing() server.BranchRouting {
	return server.BranchRouting{
		Policy:   server.RoutingPolicyServeAlwaysPreferSecure,
		Matchers: []cmux.Matcher{cmux.Any()},
	}
}

func (failingBranch) Init(server.BranchContext) {}

func (failingBranch) Serve(context.Context, server.BranchContext) error {
	return errBranchFailed
}

func (failingBranch) Stop(context.Context) {}
