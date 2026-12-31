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
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer/controller"
	"github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/testutil"
)

// key is the channel of the controllers in these specs.
const key channel.Key = 1

func gateConfig(name string, auth control.Authority) controller.GateConfig {
	return controller.GateConfig{
		Subject:   control.Subject{Key: name, Name: name},
		Authority: auth,
	}
}

// step is a call on the gate of a name, with the subjects that it moves control
// between. Both are empty when it moves no control.
type step struct {
	name string
	call func(
		*controller.Controller,
		*controller.Gate,
	) (*controller.Gate, controller.Transfer)
	from, to string
}

func (s step) moves(from, to string) step {
	s.from, s.to = from, to
	return s
}

func open(name string, auth control.Authority) step {
	return step{name: name, call: func(
		c *controller.Controller,
		_ *controller.Gate,
	) (*controller.Gate, controller.Transfer) {
		GinkgoHelper()
		return MustSucceed2(c.OpenGate(gateConfig(name, auth)))
	}}
}

func set(name string, auth control.Authority) step {
	return step{name: name, call: func(
		_ *controller.Controller,
		g *controller.Gate,
	) (*controller.Gate, controller.Transfer) {
		return g, g.SetAuthority(auth)
	}}
}

func release(name string) step {
	return step{name: name, call: func(
		_ *controller.Controller,
		g *controller.Gate,
	) (*controller.Gate, controller.Transfer) {
		return g, g.Release()
	}}
}

func subjectOf(s *controller.State) string {
	GinkgoHelper()
	if s == nil {
		return ""
	}
	Expect(s.Resource).To(Equal(key))
	return s.Subject.Key
}

var _ = Describe("Controller", func() {
	DescribeTable(
		"Should give control to the first gate with the highest authority",
		func(steps ...step) {
			c := controller.New(key, control.ConcurrencyExclusive)
			gates := make(map[string]*controller.Gate)
			leader := ""
			for i, s := range steps {
				By(fmt.Sprintf("Step %d on %s", i, s.name))
				g, t := s.call(c, gates[s.name])
				gates[s.name] = g
				Expect(t.Occurred()).To(Equal(s.from != "" || s.to != ""))
				Expect(subjectOf(t.From)).To(Equal(s.from))
				Expect(subjectOf(t.To)).To(Equal(s.to))
				if t.Occurred() {
					leader = s.to
				}
				Expect(subjectOf(c.LeadingState())).To(Equal(leader))
				for name, g := range gates {
					Expect(g.Authorized()).To(Equal(name == leader), name)
					Expect(g.Leads()).To(Equal(name == leader), name)
				}
			}
		},
		Entry(
			"when gates come and go one at a time",
			open("a", control.AuthorityAbsolute).moves("", "a"),
			release("a").moves("a", ""),
			open("b", 0).moves("", "b"),
			release("b").moves("b", ""),
		),
		Entry(
			"when each gate that opens is lower",
			open("a", 3).moves("", "a"),
			open("b", 2),
			open("c", 1),
			release("a").moves("a", "b"),
			release("b").moves("b", "c"),
			release("c").moves("c", ""),
		),
		Entry(
			"when each gate that opens is higher",
			open("a", 1).moves("", "a"),
			open("b", 2).moves("a", "b"),
			open("c", 3).moves("b", "c"),
			release("a"),
			release("c").moves("c", "b"),
		),
		Entry(
			"when the gates that open are equal",
			open("a", 2).moves("", "a"),
			open("b", 2),
			open("c", 2),
			release("a").moves("a", "b"),
			release("c"),
		),
		Entry(
			"when the leader goes and the highest of the others opened last",
			open("a", 3).moves("", "a"),
			open("b", 1),
			open("c", 2),
			release("a").moves("a", "c"),
		),
		Entry(
			"when a lower gate goes above the leader",
			open("a", 2).moves("", "a"),
			open("b", 1),
			set("b", 3).moves("a", "b"),
			release("a"),
		),
		Entry(
			"when the leader goes below another gate",
			open("a", 3).moves("", "a"),
			open("b", 2),
			set("a", 1).moves("a", "b"),
		),
		Entry(
			"when the leader goes to the authority of a gate that opened later",
			open("a", 3).moves("", "a"),
			open("b", 2),
			set("a", 2).moves("a", "a"),
		),
		Entry(
			"when the leader goes to the authority of a gate that opened first",
			open("a", 1).moves("", "a"),
			open("b", 2).moves("a", "b"),
			set("b", 1).moves("b", "a"),
		),
		Entry(
			"when a lower gate goes to the authority of a leader that opened later",
			open("a", 1).moves("", "a"),
			open("b", 2).moves("a", "b"),
			set("a", 2).moves("b", "a"),
		),
		Entry(
			"when two gates take and give back absolute control in turn",
			open("arc", 200).moves("", "arc"),
			open("a", 1),
			open("b", 1),
			set("a", control.AuthorityAbsolute).moves("arc", "a"),
			set("a", 1).moves("a", "arc"),
			set("b", control.AuthorityAbsolute).moves("arc", "b"),
			set("b", 1).moves("b", "arc"),
		),
		Entry(
			"when a released gate changes its authority",
			open("a", 3).moves("", "a"),
			open("b", 2),
			release("a").moves("a", "b"),
			set("a", control.AuthorityAbsolute),
			release("a"),
			release("b").moves("b", ""),
			set("b", 1),
		),
	)

	It("Should report the subject and both authorities in a transfer", func() {
		c := controller.New(key, control.ConcurrencyExclusive)
		cfg := gateConfig("ana", 5)
		cfg.Subject = control.Subject{
			Key: "ana", Name: "Ana", Group: 3,
			Source: &control.Reference{Type: "schematic", Key: "1"},
			Owner:  &control.Reference{Type: "user", Key: "2"},
		}
		g, t := MustSucceed2(c.OpenGate(cfg))
		state := controller.State{Subject: cfg.Subject, Resource: key, Authority: 5}
		Expect(t).To(Equal(controller.Transfer{To: &state}))
		Expect(c.LeadingState()).To(Equal(&state))
		lower := state
		lower.Authority = 4
		Expect(g.SetAuthority(4)).To(Equal(controller.Transfer{
			From: &state,
			To:   &lower,
		}))
	})

	It("Should refuse a second gate of one subject", func() {
		c := controller.New(key, control.ConcurrencyExclusive)
		g, _ := MustSucceed2(c.OpenGate(gateConfig("a", 1)))
		Expect(c.OpenGate(gateConfig("a", 2))).Error().To(SatisfyAll(
			MatchError(control.ErrSubjectTaken),
			MatchError(ContainSubstring(
				"control subject [a]<a> is already registered on the channel",
			)),
		))
		Expect(g.Authorized()).To(BeTrue())
		g.Release()
		MustSucceed2(c.OpenGate(gateConfig("a", 2)))
	})

	DescribeTable(
		"Should refuse a gate that must open with control and gets none",
		func(concurrency control.Concurrency, auth control.Authority, refused bool) {
			c := controller.New(key, concurrency)
			cfg := gateConfig("a", 2)
			cfg.ErrOnUnauthorized = true
			a, _ := MustSucceed2(c.OpenGate(cfg))
			cfg = gateConfig("b", auth)
			cfg.ErrOnUnauthorized = true
			if !refused {
				b, _ := MustSucceed2(c.OpenGate(cfg))
				Expect(b.Authorized()).To(BeTrue())
				return
			}
			Expect(c.OpenGate(cfg)).Error().To(MatchError(control.ErrHeld))
			Expect(a.Release()).To(Equal(controller.Transfer{From: &controller.State{
				Subject: gateConfig("a", 2).Subject, Resource: key, Authority: 2,
			}}))
			MustSucceed2(c.OpenGate(cfg))
		},
		Entry(
			"lower, exclusive",
			control.ConcurrencyExclusive,
			control.Authority(1),
			true,
		),
		Entry(
			"equal, exclusive",
			control.ConcurrencyExclusive,
			control.Authority(2),
			true,
		),
		Entry(
			"higher, exclusive",
			control.ConcurrencyExclusive,
			control.Authority(3),
			false,
		),
		Entry("lower, shared", control.ConcurrencyShared, control.Authority(1), true),
		Entry("equal, shared", control.ConcurrencyShared, control.Authority(2), false),
	)

	It("Should give shared control to each gate with the highest authority", func() {
		c := controller.New(key, control.ConcurrencyShared)
		a, _ := MustSucceed2(c.OpenGate(gateConfig("a", 2)))
		b, t := MustSucceed2(c.OpenGate(gateConfig("b", 2)))
		Expect(t.Occurred()).To(BeFalse())
		low, t := MustSucceed2(c.OpenGate(gateConfig("low", 1)))
		Expect(t.Occurred()).To(BeFalse())
		Expect(a.Authorized()).To(BeTrue())
		Expect(b.Authorized()).To(BeTrue())
		Expect(low.Authorized()).To(BeFalse())
		Expect(a.Leads()).To(BeTrue())
		Expect(b.Leads()).To(BeFalse())
		a.Release()
		Expect(b.Leads()).To(BeTrue())
	})

	It("Should leave no leader after gates open and close at once", func() {
		c := controller.New(key, control.ConcurrencyExclusive)
		var wg sync.WaitGroup
		for i := range 10 {
			wg.Go(func() {
				defer GinkgoRecover()
				for j := range 200 {
					name := fmt.Sprintf("g-%d-%d", i, j)
					g, _ := MustSucceed2(c.OpenGate(gateConfig(name, 1)))
					c.LeadingState()
					g.Release()
				}
			})
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			wg.Wait()
		}()
		Eventually(done, 10*time.Second).Should(BeClosed())
		Expect(c.LeadingState()).To(BeNil())
	})
})
