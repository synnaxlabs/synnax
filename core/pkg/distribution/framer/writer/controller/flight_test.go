// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer/controller"
	"github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Flight", func() {
	open := func(
		c *controller.Controller,
		name string,
		auth control.Authority,
		f *controller.Flight,
	) *controller.Gate {
		GinkgoHelper()
		cfg := gateConfig(name, auth)
		cfg.Flight = f
		g, _ := MustSucceed2(c.OpenGate(cfg))
		return g
	}
	keepNone := func(channel.Key) bool { return false }

	It("Should mark the write of a gate only while the gate has control", func() {
		c := controller.New(key, control.ConcurrencyExclusive)
		open(c, "holder", 2, nil)
		f := controller.NewFlight()
		g := open(c, "low", 1, f)
		Expect(g.Enter()).To(BeFalse())
		next := controller.NewFlight()
		Expect(open(c, "next", 3, next).Enter()).To(BeTrue())
		Expect(next.Pending()).To(BeNil())
	})

	DescribeTable(
		"Should hold the next holder's write until the write that lost control ends",
		func(
			concurrency control.Concurrency,
			transfer func(
				c *controller.Controller,
				old *controller.Gate,
				next *controller.Flight,
			) *controller.Gate,
		) {
			c := controller.New(key, concurrency)
			oldFlight, nextFlight := controller.NewFlight(), controller.NewFlight()
			old := open(c, "old", 2, oldFlight)
			Expect(old.Enter()).To(BeTrue())
			next := transfer(c, old, nextFlight)
			Expect(old.Enter()).To(BeFalse())
			Eventually(oldFlight.Lost()).Should(Receive())
			Expect(next.Enter()).To(BeTrue())
			pending := nextFlight.Pending()
			Expect(pending).ToNot(BeNil())
			Expect(pending).ToNot(BeClosed())
			oldFlight.End()
			Expect(pending).To(BeClosed())
			Expect(nextFlight.Pending()).To(BeNil())
		},
		Entry(
			"when a higher gate opens on an exclusive channel",
			control.ConcurrencyExclusive,
			func(
				c *controller.Controller,
				_ *controller.Gate,
				next *controller.Flight,
			) *controller.Gate {
				return open(c, "next", 3, next)
			},
		),
		Entry(
			"when a higher gate opens on a shared channel",
			control.ConcurrencyShared,
			func(
				c *controller.Controller,
				_ *controller.Gate,
				next *controller.Flight,
			) *controller.Gate {
				return open(c, "next", 3, next)
			},
		),
		Entry(
			"when an equal gate raises its authority on a shared channel",
			control.ConcurrencyShared,
			func(
				c *controller.Controller,
				_ *controller.Gate,
				next *controller.Flight,
			) *controller.Gate {
				g := open(c, "next", 2, next)
				Expect(g.SetAuthority(3).Occurred()).To(BeTrue())
				return g
			},
		),
		Entry(
			"when the holder lowers its authority on an exclusive channel",
			control.ConcurrencyExclusive,
			func(
				c *controller.Controller,
				old *controller.Gate,
				next *controller.Flight,
			) *controller.Gate {
				g := open(c, "next", 1, next)
				Expect(old.SetAuthority(0).Occurred()).To(BeTrue())
				return g
			},
		),
	)

	DescribeTable(
		"Should hold no write when no gate with a write in flight loses control",
		func(
			concurrency control.Concurrency,
			transfer func(c *controller.Controller, old *controller.Gate),
		) {
			c := controller.New(key, concurrency)
			oldFlight := controller.NewFlight()
			old := open(c, "old", 2, oldFlight)
			Expect(old.Enter()).To(BeTrue())
			transfer(c, old)
			Expect(oldFlight.Lost()).ToNot(Receive())
			Expect(oldFlight.Drop(nil, keepNone)).To(BeEmpty())
		},
		Entry(
			"when a lower gate opens",
			control.ConcurrencyExclusive,
			func(c *controller.Controller, _ *controller.Gate) {
				open(c, "lower", 1, controller.NewFlight())
			},
		),
		Entry(
			"when an equal gate opens on a shared channel",
			control.ConcurrencyShared,
			func(c *controller.Controller, _ *controller.Gate) {
				open(c, "equal", 2, controller.NewFlight())
			},
		),
		Entry(
			"when the holder lowers to equal on a shared channel",
			control.ConcurrencyShared,
			func(c *controller.Controller, old *controller.Gate) {
				open(c, "lower", 1, controller.NewFlight())
				old.SetAuthority(1)
			},
		),
		Entry(
			"when another gate releases",
			control.ConcurrencyShared,
			func(c *controller.Controller, _ *controller.Gate) {
				open(c, "peer", 2, nil).Release()
			},
		),
	)

	It(
		"Should hold no write of a gate that lost control with no write in flight",
		func() {
			c := controller.New(key, control.ConcurrencyExclusive)
			open(c, "old", 1, controller.NewFlight())
			next := controller.NewFlight()
			Expect(open(c, "next", 2, next).Enter()).To(BeTrue())
			Expect(next.Pending()).To(BeNil())
		},
	)

	It(
		"Should hold the next holder until the last write that lost control ends",
		func() {
			c := controller.New(key, control.ConcurrencyShared)
			first, second := controller.NewFlight(), controller.NewFlight()
			Expect(open(c, "first", 1, first).Enter()).To(BeTrue())
			Expect(open(c, "second", 1, second).Enter()).To(BeTrue())
			next := controller.NewFlight()
			Expect(open(c, "next", 2, next).Enter()).To(BeTrue())
			first.End()
			pending := next.Pending()
			Expect(pending).ToNot(BeNil())
			Expect(pending).ToNot(BeClosed())
			second.End()
			Expect(pending).To(BeClosed())
			Expect(next.Pending()).To(BeNil())
		},
	)

	It(
		"Should end the next holder's wait when a transfer lands as the write ends",
		func() {
			for range 200 {
				c := controller.New(key, control.ConcurrencyExclusive)
				old := controller.NewFlight()
				Expect(open(c, "old", 1, old).Enter()).To(BeTrue())
				ended := make(chan struct{})
				go func() {
					defer close(ended)
					old.End()
				}()
				next := controller.NewFlight()
				Expect(open(c, "next", 2, next).Enter()).To(BeTrue())
				Eventually(ended).Should(BeClosed())
				Eventually(next.Pending).Should(BeNil())
			}
		},
	)

	It("Should hold a later holder until the writes of every earlier loss end", func() {
		c := controller.New(key, control.ConcurrencyExclusive)
		first, second := controller.NewFlight(), controller.NewFlight()
		Expect(open(c, "first", 1, first).Enter()).To(BeTrue())
		secondGate := open(c, "second", 2, second)
		Expect(secondGate.Enter()).To(BeTrue())
		third := controller.NewFlight()
		Expect(open(c, "third", 3, third).Enter()).To(BeTrue())
		second.End()
		pending := third.Pending()
		Expect(pending).ToNot(BeNil())
		Expect(pending).ToNot(BeClosed())
		first.End()
		Expect(pending).To(BeClosed())
		Expect(third.Pending()).To(BeNil())
	})

	It("Should keep a lost gate that keep reports stale until the write ends", func() {
		const other channel.Key = 2
		keptC := controller.New(key, control.ConcurrencyExclusive)
		droppedC := controller.New(other, control.ConcurrencyExclusive)
		f := controller.NewFlight()
		Expect(open(keptC, "old", 1, f).Enter()).To(BeTrue())
		Expect(open(droppedC, "old", 1, f).Enter()).To(BeTrue())
		nextKept, nextDropped := controller.NewFlight(), controller.NewFlight()
		Expect(open(keptC, "next", 2, nextKept).Enter()).To(BeTrue())
		Expect(open(droppedC, "next", 2, nextDropped).Enter()).To(BeTrue())
		keep := func(k channel.Key) bool { return k == key }
		Expect(f.Drop(nil, keep)).To(ConsistOf(other))
		Expect(nextDropped.Pending()).To(BeNil())
		pending := nextKept.Pending()
		Expect(pending).ToNot(BeNil())
		Expect(f.Drop(nil, keep)).To(BeEmpty())
		Expect(pending).ToNot(BeClosed())
		Expect(nextKept.Pending()).To(Equal(pending))
		f.End()
		Expect(pending).To(BeClosed())
		Expect(nextKept.Pending()).To(BeNil())
	})

	It("Should wait again after the same write drops a channel and regains it", func() {
		c := controller.New(key, control.ConcurrencyExclusive)
		f, other := controller.NewFlight(), controller.NewFlight()
		g := open(c, "regains", 1, f)
		Expect(g.Enter()).To(BeTrue())
		Expect(open(c, "other", 2, other).Enter()).To(BeTrue())
		Expect(f.Drop(nil, keepNone)).To(ConsistOf(key))
		g.SetAuthority(3)
		Expect(g.Enter()).To(BeTrue())
		pending := f.Pending()
		Expect(pending).ToNot(BeNil())
		Expect(pending).ToNot(BeClosed())
		other.End()
		Expect(pending).To(BeClosed())
		Expect(f.Pending()).To(BeNil())
	})

	It("Should drop only the gates that lost control", func() {
		const other channel.Key = 2
		lost := controller.New(key, control.ConcurrencyExclusive)
		kept := controller.New(other, control.ConcurrencyExclusive)
		f := controller.NewFlight()
		Expect(open(lost, "old", 1, f).Enter()).To(BeTrue())
		Expect(open(kept, "old", 1, f).Enter()).To(BeTrue())
		next := controller.NewFlight()
		Expect(open(lost, "next", 2, next).Enter()).To(BeTrue())
		Expect(f.Drop(nil, keepNone)).To(ConsistOf(key))
		Expect(next.Pending()).To(BeNil())
		Expect(f.Drop(nil, keepNone)).To(BeEmpty())
		nextKept := controller.NewFlight()
		Expect(open(kept, "next", 2, nextKept).Enter()).To(BeTrue())
		pending := nextKept.Pending()
		Expect(pending).ToNot(BeNil())
		Expect(pending).ToNot(BeClosed())
		f.End()
		Expect(pending).To(BeClosed())
		Expect(nextKept.Pending()).To(BeNil())
	})
})
