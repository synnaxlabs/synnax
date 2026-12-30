// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package throttle_test

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Config", func() {
	It("Should take each field that the override sets", func() {
		clock := timetestutil.NewClock(time.Unix(0, 0))
		base := throttle.Config{Clock: xtime.Real, Counters: 1}
		Expect(base.Override(throttle.Config{})).To(Equal(base))
		Expect(base.Override(throttle.Config{Clock: clock, Counters: 2})).
			To(Equal(throttle.Config{Clock: clock, Counters: 2}))
	})
	It("Should refuse a config with no clock", func() {
		Expect(throttle.Config{Counters: 1}.Validate()).
			To(MatchError(ContainSubstring("clock: must be non-nil")))
	})
	It("Should refuse a negative number of counters", func() {
		Expect(throttle.New(throttle.Config{Counters: -1})).Error().
			To(MatchError(ContainSubstring("counters")))
	})
})

var _ = Describe("Throttle", func() {
	const local = "10.0.0.1"
	var (
		clock *timetestutil.Clock
		t     *throttle.Throttle
	)
	from := func(ctx context.Context, remote string) freighter.Context {
		return freighter.Context{Context: ctx, Remote: address.Address(remote)}
	}
	wrong := func() error { return auth.ErrInvalidCredentials }
	// fail runs a failed check and returns how long the Throttle holds its answer.
	fail := func(ctx context.Context, username, remote string) time.Duration {
		GinkgoHelper()
		start := clock.Now()
		result := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			result <- t.Check(from(ctx, remote), username, wrong)
		}()
		var (
			err  error
			held time.Duration
		)
		Eventually(func() bool {
			select {
			case err = <-result:
				return true
			default:
				return clock.Pending() == 1
			}
		}).Should(BeTrue())
		if clock.Pending() == 1 {
			held = clock.Deadlines()[0].Sub(start)
			clock.Advance(held)
			Eventually(result).Should(Receive(&err))
		}
		Expect(err).To(MatchError(auth.ErrInvalidCredentials))
		return held
	}
	failures := func(
		ctx context.Context,
		count int,
		username, remote string,
	) []time.Duration {
		GinkgoHelper()
		held := make([]time.Duration, count)
		for i := range held {
			held[i] = fail(ctx, username, remote)
		}
		return held
	}
	BeforeEach(func() {
		clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
		t = MustSucceed(throttle.New(throttle.Config{Clock: clock}))
	})
	It("Should hold each failure for longer, up to 4 seconds", func(ctx SpecContext) {
		Expect(failures(ctx, 7, "alice", local+":1")).To(Equal([]time.Duration{
			0, 0, 0, time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second,
		}))
	})
	DescribeTable("Should count each spelling that logs in to one user as one",
		func(ctx SpecContext, username, other string) {
			failures(ctx, 3, username, local+":1")
			Expect(fail(ctx, other, "10.0.0.2:1")).To(Equal(time.Second))
		},
		Entry("another letter case", "alice", "ALICE"),
		Entry("full-width letters", "alice", "\uff41lice"),
		Entry("a decomposed accent", "ren\u00e9", "rene\u0301"),
		Entry("a name that no user can have", "not a name", "not a name"),
	)
	It("Should answer a correct password at once and clear the failures", func(
		ctx SpecContext,
	) {
		failures(ctx, 6, "alice", local+":1")
		Expect(t.Check(from(ctx, local+":1"), "alice", func() error { return nil })).
			To(Succeed())
		Expect(clock.Pending()).To(BeZero())
		Expect(failures(ctx, 4, "alice", local+":1")).
			To(Equal([]time.Duration{0, 0, 0, time.Second}))
	})
	It("Should answer a correct password while it holds failures", func(
		ctx SpecContext,
	) {
		failures(ctx, 3, "alice", local+":1")
		result := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			result <- t.Check(from(ctx, local+":1"), "alice", wrong)
		}()
		Eventually(clock.Pending).Should(Equal(1))
		Expect(t.Check(from(ctx, local+":1"), "alice", func() error { return nil })).
			To(Succeed())
		Expect(clock.Pending()).To(Equal(1))
		clock.Advance(time.Second)
		Eventually(result).Should(Receive(MatchError(auth.ErrInvalidCredentials)))
	})
	It("Should count the time of the check in the delay", func(ctx SpecContext) {
		failures(ctx, 3, "alice", local+":1")
		Expect(t.Check(from(ctx, local+":1"), "alice", func() error {
			clock.Advance(time.Second)
			return auth.ErrInvalidCredentials
		})).To(MatchError(auth.ErrInvalidCredentials))
	})
	It("Should forget failures 15 minutes after the last one", func(ctx SpecContext) {
		failures(ctx, 6, "alice", local+":1")
		clock.Advance(14 * time.Minute)
		Expect(fail(ctx, "alice", local+":1")).To(Equal(4 * time.Second))
		clock.Advance(15*time.Minute + time.Second)
		Expect(fail(ctx, "alice", local+":1")).To(BeZero())
	})
	DescribeTable("Should hold failures of many usernames from one network",
		func(ctx SpecContext, format, same, other string) {
			for i := range 20 {
				Expect(fail(ctx, fmt.Sprint("user", i), fmt.Sprintf(format, i+1))).
					To(BeZero())
			}
			Expect(fail(ctx, "bob", other)).To(BeZero())
			Expect(fail(ctx, "carol", same)).To(Equal(time.Second))
		},
		Entry("IPv4", "10.0.0.1:%d", "10.0.0.1:99", "10.0.0.2:99"),
		Entry("IPv4 in IPv6", "[::ffff:10.0.0.1]:%d", "10.0.0.1:99", "10.0.0.2:99"),
		Entry(
			"IPv6",
			"[2001:db8::%x]:1",
			"[2001:db8::ffff]:1",
			"[2001:db8:0:1::1]:1",
		),
	)
	It("Should count only the username of a request with no address", func(
		ctx SpecContext,
	) {
		for i := range 30 {
			Expect(fail(ctx, fmt.Sprint("user", i), "")).To(BeZero())
		}
	})
	It("Should keep no more counts than its counters", func(ctx SpecContext) {
		t = MustSucceed(throttle.New(throttle.Config{Clock: clock, Counters: 1}))
		for i := range 3 {
			Expect(fail(ctx, fmt.Sprint("user", i), "")).To(BeZero())
		}
		Expect(fail(ctx, "alice", "")).To(Equal(time.Second))
	})
	It("Should not hold or count another error", func(ctx SpecContext) {
		broken := errors.New("broken")
		for range 10 {
			Expect(t.Check(from(ctx, local+":1"), "alice", func() error {
				return broken
			})).To(MatchError(broken))
		}
		Expect(fail(ctx, "alice", local+":1")).To(BeZero())
	})
	It("Should answer nothing late to a request that ended", func(ctx SpecContext) {
		failures(ctx, 3, "alice", local+":1")
		ended, cancel := context.WithCancel(ctx)
		Expect(t.Check(from(ended, local+":1"), "alice", func() error {
			cancel()
			return auth.ErrInvalidCredentials
		})).To(MatchError(auth.ErrInvalidCredentials))
		clock.Advance(time.Second)
	})
	Describe("Places", func() {
		// start runs a check in the background. It returns the channel that closes when
		// the check runs, and the one that gets its result.
		start := func(
			ctx context.Context,
			username, remote string,
			result error,
		) (<-chan struct{}, <-chan error) {
			ran, done := make(chan struct{}), make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				done <- t.Check(from(ctx, remote), username, func() error {
					close(ran)
					return result
				})
			}()
			return ran, done
		}
		// drop sends a wrong password, and drops the request once the check ran.
		drop := func(ctx context.Context, username, remote string) {
			GinkgoHelper()
			dropped, cancel := context.WithCancel(ctx)
			defer cancel()
			Expect(t.Check(from(dropped, remote), username, func() error {
				cancel()
				return auth.ErrInvalidCredentials
			})).To(MatchError(auth.ErrInvalidCredentials))
		}
		// fill takes the 4 places of alice on the local network for 4 seconds.
		fill := func(ctx context.Context) {
			GinkgoHelper()
			failures(ctx, 5, "alice", local+":1")
			for range 4 {
				drop(ctx, "alice", local+":1")
			}
			Expect(clock.Pending()).To(Equal(4))
		}
		It("Should keep the places of dropped requests until their delay ends", func(
			ctx SpecContext,
		) {
			fill(ctx)
			clock.Advance(2 * time.Second)
			ran, done := start(ctx, "alice", local+":2", nil)
			Eventually(clock.Pending).Should(Equal(5))
			clock.Advance(2*time.Second - 1)
			Expect(ran).ToNot(BeClosed())
			clock.Advance(1)
			Eventually(ran).Should(BeClosed())
			Eventually(done).Should(Receive(Succeed()))
		})
		It("Should run a check that waited 2.5 seconds for a place", func(
			ctx SpecContext,
		) {
			block := make(chan struct{})
			var blocked []<-chan error
			for range 4 {
				entered, done := make(chan struct{}), make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					done <- t.Check(from(ctx, local+":1"), "alice", func() error {
						close(entered)
						<-block
						return nil
					})
				}()
				Eventually(entered).Should(BeClosed())
				blocked = append(blocked, done)
			}
			ran, done := start(ctx, "alice", local+":2", nil)
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(2500*time.Millisecond - 1)
			Expect(ran).ToNot(BeClosed())
			clock.Advance(1)
			Eventually(done).Should(Receive(Succeed()))
			By("giving the place of a correct password to the next check at once")
			_, next := start(ctx, "alice", local+":2", nil)
			Eventually(clock.Pending).Should(Equal(1))
			close(block)
			Eventually(next).Should(Receive(Succeed()))
			for _, done := range blocked {
				Eventually(done).Should(Receive(Succeed()))
			}
			Expect(clock.Pending()).To(BeZero())
		})
		It("Should run no check of a request that ends in the line", func(
			ctx SpecContext,
		) {
			fill(ctx)
			dropped, cancel := context.WithCancel(ctx)
			ran, done := start(dropped, "alice", local+":2", nil)
			Eventually(clock.Pending).Should(Equal(5))
			cancel()
			Eventually(done).Should(Receive(MatchError(context.Canceled)))
			clock.Advance(4 * time.Second)
			Expect(ran).ToNot(BeClosed())
		})
		DescribeTable("Should not slow a correct password while a guesser fills alice",
			func(ctx SpecContext, username, remote string) {
				fill(ctx)
				Expect(t.Check(from(ctx, remote), username, func() error {
					return nil
				})).To(Succeed())
				clock.Advance(4 * time.Second)
			},
			Entry("of another username on the network", "bob", local+":2"),
			Entry("of alice on another network", "alice", "10.0.0.2:1"),
		)
		It("Should limit the checks of many usernames from one network", func(
			ctx SpecContext,
		) {
			for i := range 22 {
				fail(ctx, fmt.Sprint("user", i), local+":1")
			}
			for i := range 16 {
				drop(ctx, fmt.Sprint("other", i), local+":1")
			}
			Expect(clock.Pending()).To(Equal(16))
			Expect(t.Check(from(ctx, "10.0.0.2:1"), "bob", func() error {
				return nil
			})).To(Succeed())
			dropped, cancel := context.WithCancel(ctx)
			ran, done := start(dropped, "carol", local+":2", nil)
			Eventually(clock.Pending).Should(Equal(17))
			cancel()
			Eventually(done).Should(Receive(MatchError(context.Canceled)))
			Expect(ran).ToNot(BeClosed())
			_, done = start(ctx, "carol", local+":2", nil)
			Eventually(clock.Pending).Should(Equal(17))
			clock.Advance(4 * time.Second)
			Eventually(done).Should(Receive(Succeed()))
		})
	})
})
