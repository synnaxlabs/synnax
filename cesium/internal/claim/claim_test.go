// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package claim_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Claim", func() {
	var (
		s       *claim.Set[*int]
		opened  int
		openErr error
	)
	open := func() (*int, error) {
		if openErr != nil {
			return nil, openErr
		}
		opened++
		v := opened
		return &v, nil
	}
	live := func(start telem.TimeStamp) claim.Config[*int] {
		return claim.Config[*int]{
			Open:      open,
			TimeRange: start.Range(telem.TimeStampMax),
		}
	}
	bounded := func(start telem.TimeStamp) claim.Config[*int] {
		return claim.Config[*int]{
			Open:      open,
			TimeRange: start.SpanRange(1),
			Bounded:   true,
		}
	}
	// refused matches the refusal of an open on a held range that prints as tr.
	refused := func(tr string) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(claim.ErrHeld),
			MatchError("time range "+tr+": held by another writer"),
		)
	}
	// invalid matches the refusal of a resize on a held range that prints as tr. It
	// checks both sentinels with the standard errors.Is, through MatchError, and with
	// x/errors.Is.
	invalid := func(tr string) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(claim.ErrHeld),
			MatchError(validate.ErrValidation),
			Satisfy(func(err error) bool {
				return errors.Is(err, claim.ErrHeld) &&
					errors.Is(err, validate.ErrValidation)
			}),
			MatchError("time range "+tr+": held by another writer: validation error"),
		)
	}
	// opening returns live(10 * telem.SecondTS) with an Open that calls then only after
	// release closes, and a channel that closes when that Open starts.
	opening := func(
		release <-chan struct{},
		then func() (*int, error),
	) (claim.Config[*int], <-chan struct{}) {
		started := make(chan struct{})
		cfg := live(10 * telem.SecondTS)
		cfg.Open = func() (*int, error) {
			close(started)
			<-release
			return then()
		}
		return cfg, started
	}
	BeforeEach(func() {
		s = &claim.Set[*int]{}
		opened = 0
		openErr = nil
	})

	Describe("Open", func() {
		DescribeTable(
			"Should refuse an invalid config and open nothing",
			func(cfg claim.Config[*int], msg string) {
				Expect(s.Open(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(msg),
				))
				Expect(opened).To(BeZero())
				MustSucceed(s.Hold(telem.TimeRangeMax))
			},
			Entry(
				"with no Open",
				claim.Config[*int]{
					TimeRange: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
				},
				"open: must be non-nil",
			),
			Entry(
				"with a zero TimeRange",
				claim.Config[*int]{Open: open},
				"time_range: must be non-zero",
			),
		)

		It("Should open a region with its own resource", func() {
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(*c.Resource()).To(Equal(1))
		})

		It("Should join the region that the time range reaches", func() {
			a := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			b := MustSucceed(s.Open(live(20 * telem.SecondTS)))
			Expect(b.Resource()).To(BeIdenticalTo(a.Resource()))
			Expect(opened).To(Equal(1))
		})

		It("Should wait for a hold that it reaches to release", func() {
			release := MustSucceed(
				s.Hold((5 * telem.SecondTS).Range(15 * telem.SecondTS)),
			)
			joined := make(chan *claim.Claim[*int], 1)
			go func() {
				defer GinkgoRecover()
				joined <- MustSucceed(s.Open(live(10 * telem.SecondTS)))
			}()
			Consistently(joined).ShouldNot(Receive())
			release()
			var c *claim.Claim[*int]
			Eventually(joined).Should(Receive(&c))
			Expect(c.Resource()).To(HaveValue(Equal(1)))
		})

		It("Should refuse a bounded claim that starts inside a claim", func() {
			MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(s.Open(bounded(20 * telem.SecondTS))).Error().
				To(refused("1970-01-01T00:00:20Z - .000000001 (1ns)"))
		})

		It("Should refuse an open that reaches two claims", func() {
			MustSucceed(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (5 * telem.SecondTS).Range(8 * telem.SecondTS),
			}))
			MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (6 * telem.SecondTS).Range(12 * telem.SecondTS),
			})).Error().To(refused("1970-01-01T00:00:10Z - :12 (2s)"))
		})

		It("Should let a live claim open over a bounded claim", func() {
			b := MustSucceed(s.Open(bounded(20 * telem.SecondTS)))
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(c.Resource()).ToNot(BeIdenticalTo(b.Resource()))
		})

		It("Should remove a region whose resource fails to open", func() {
			openErr = errors.New("failed")
			Expect(s.Open(live(10 * telem.SecondTS))).Error().To(MatchError(openErr))
			openErr = nil
			MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(opened).To(Equal(1))
		})

		It("Should remove a region whose resource panics on open", func() {
			cfg := live(10 * telem.SecondTS)
			cfg.Open = func() (*int, error) { panic("open") }
			Expect(func() { MustSucceed(s.Open(cfg)) }).To(PanicWith("open"))
			MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(opened).To(Equal(1))
		})

		It("Should wait for a region that is opening, then join it", func() {
			release := make(chan struct{})
			cfg, started := opening(release, open)
			first := make(chan *claim.Claim[*int], 1)
			go func() {
				defer GinkgoRecover()
				first <- MustSucceed(s.Open(cfg))
			}()
			Eventually(started).Should(BeClosed())
			second := make(chan *claim.Claim[*int], 1)
			go func() {
				defer GinkgoRecover()
				second <- MustSucceed(s.Open(live(20 * telem.SecondTS)))
			}()
			Consistently(second).ShouldNot(Receive())
			close(release)
			var a, b *claim.Claim[*int]
			Eventually(first).Should(Receive(&a))
			Eventually(second).Should(Receive(&b))
			Expect(b.Resource()).To(BeIdenticalTo(a.Resource()))
			Expect(opened).To(Equal(1))
		})

		failure := errors.New("failed")
		DescribeTable(
			"Should let a waiting open take over a region whose resource fails to open",
			func(then func() (*int, error), openFirst func(claim.Config[*int])) {
				release := make(chan struct{})
				cfg, started := opening(release, then)
				failed := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(failed)
					openFirst(cfg)
				}()
				Eventually(started).Should(BeClosed())
				second := make(chan *claim.Claim[*int], 1)
				go func() {
					defer GinkgoRecover()
					second <- MustSucceed(s.Open(live(20 * telem.SecondTS)))
				}()
				Consistently(second).ShouldNot(Receive())
				close(release)
				Eventually(failed).Should(BeClosed())
				var c *claim.Claim[*int]
				Eventually(second).Should(Receive(&c))
				Expect(c.Resource()).To(HaveValue(Equal(1)))
				Expect(opened).To(Equal(1))
			},
			Entry(
				"with an error",
				func() (*int, error) { return nil, failure },
				func(cfg claim.Config[*int]) {
					GinkgoHelper()
					Expect(s.Open(cfg)).Error().To(MatchError(failure))
				},
			),
			Entry(
				"with a panic",
				func() (*int, error) { panic("open") },
				func(cfg claim.Config[*int]) {
					GinkgoHelper()
					Expect(func() { MustSucceed(s.Open(cfg)) }).To(PanicWith("open"))
				},
			),
		)
	})

	Describe("Hold", func() {
		DescribeTable(
			"Should refuse a time range that reaches a claim",
			func(cfg claim.Config[*int], tr string) {
				MustSucceed(s.Open(cfg))
				Expect(s.Hold((5 * telem.SecondTS).Range(15 * telem.SecondTS))).Error().
					To(refused(tr))
			},
			Entry(
				"that is not bounded",
				live(10*telem.SecondTS),
				"1970-01-01T00:00:10Z - :15 (5s)",
			),
			Entry(
				"that is bounded",
				bounded(10*telem.SecondTS),
				"1970-01-01T00:00:10Z - .000000001 (1ns)",
			),
		)

		It("Should wait for a region that is opening, then refuse its claim", func() {
			release := make(chan struct{})
			cfg, started := opening(release, open)
			first := make(chan *claim.Claim[*int], 1)
			go func() {
				defer GinkgoRecover()
				first <- MustSucceed(s.Open(cfg))
			}()
			Eventually(started).Should(BeClosed())
			refusedHold := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(refusedHold)
				Expect(s.Hold((5 * telem.SecondTS).Range(15 * telem.SecondTS))).Error().
					To(refused("1970-01-01T00:00:10Z - :15 (5s)"))
			}()
			Consistently(refusedHold).ShouldNot(BeClosed())
			close(release)
			Eventually(first).Should(Receive())
			Eventually(refusedHold).Should(BeClosed())
		})

		It("Should wait for a hold that it reaches to release", func() {
			release := MustSucceed(
				s.Hold((5 * telem.SecondTS).Range(15 * telem.SecondTS)),
			)
			second := make(chan func(), 1)
			go func() {
				defer GinkgoRecover()
				second <- MustSucceed(s.Hold(
					(10 * telem.SecondTS).Range(20 * telem.SecondTS),
				))
			}()
			Consistently(second).ShouldNot(Receive())
			release()
			Eventually(second).Should(Receive())
		})
	})

	Describe("HeldError", func() {
		// heldBy matches a HeldError of a region or hold on tr that the refused call
		// reached in reached, with the given holders.
		heldBy := func(
			tr telem.TimeRange,
			reached telem.TimeRange,
			holders ...any,
		) types.GomegaMatcher {
			return SatisfyAll(
				MatchError(claim.ErrHeld),
				WithTransform(func(err error) claim.HeldError {
					held, _ := errors.AsType[claim.HeldError](err)
					return held
				}, SatisfyAll(
					HaveField("TimeRange", tr),
					HaveField("Reached", reached),
					HaveField("Holders", ConsistOf(holders...)),
				)),
			)
		}
		withHolder := func(cfg claim.Config[*int], holder any) claim.Config[*int] {
			cfg.Holder = holder
			return cfg
		}

		DescribeTable("Should build the refusal of a time range that a claim reaches",
			func(resize bool) {
				tr := (10 * telem.SecondTS).Range(20 * telem.SecondTS)
				refused := (15 * telem.SecondTS).Range(30 * telem.SecondTS)
				reached := (15 * telem.SecondTS).Range(20 * telem.SecondTS)
				err := claim.NewHeldError(tr, refused, []any{"a"}, resize)
				Expect(err).To(heldBy(tr, reached, "a"))
				if resize {
					Expect(err).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(fmt.Sprintf(
							"time range %v: held by another writer: validation error",
							reached,
						)),
					))
				} else {
					Expect(err).To(SatisfyAll(
						Not(MatchError(validate.ErrValidation)),
						MatchError(fmt.Sprintf(
							"time range %v: held by another writer",
							reached,
						)),
					))
				}
			},
			Entry("for an open or a hold", false),
			Entry("for a resize", true),
		)

		It("Should carry the time range and each holder of a region", func() {
			MustSucceed(s.Open(withHolder(live(10*telem.SecondTS), "a")))
			MustSucceed(s.Open(withHolder(live(20*telem.SecondTS), "b")))
			region := (10 * telem.SecondTS).Range(telem.TimeStampMax)
			Expect(
				s.Hold((5 * telem.SecondTS).Range(15 * telem.SecondTS)),
			).Error().To(heldBy(
				region,
				(10 * telem.SecondTS).Range(15*telem.SecondTS),
				"a",
				"b",
			))
		})

		It("Should carry the holder of a bounded claim that an open reaches", func() {
			MustSucceed(s.Open(withHolder(bounded(10*telem.SecondTS), "a")))
			Expect(
				s.Open(withHolder(bounded(10*telem.SecondTS), "b")),
			).Error().To(heldBy(
				(10 * telem.SecondTS).SpanRange(1),
				(10 * telem.SecondTS).SpanRange(1),
				"a",
			))
		})

		It("Should carry the holder of the region that a resize reaches", func() {
			MustSucceed(s.Open(withHolder(bounded(10*telem.SecondTS), "a")))
			c := MustSucceed(s.Open(withHolder(bounded(1*telem.SecondTS), "b")))
			Expect(c.Reach(20 * telem.SecondTS)).To(heldBy(
				(10 * telem.SecondTS).SpanRange(1),
				(10 * telem.SecondTS).SpanRange(1),
				"a",
			))
		})

		It("Should carry no holder for a hold that a resize reaches", func() {
			tr := (5 * telem.SecondTS).Range(15 * telem.SecondTS)
			release := MustSucceed(s.Hold(tr))
			c := MustSucceed(s.Open(withHolder(bounded(1*telem.SecondTS), "a")))
			Expect(c.Reach(20 * telem.SecondTS)).To(heldBy(tr, tr))
			release()
		})
	})

	Describe("ResourceAt", func() {
		It("Should return the resource of a region the range reaches", func() {
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(MustBeOK(s.ResourceAt((15 * telem.SecondTS).SpanRange(1)))).
				To(BeIdenticalTo(c.Resource()))
		})

		It("Should prefer a bounded region", func() {
			b := MustSucceed(s.Open(bounded(20 * telem.SecondTS)))
			MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(MustBeOK(s.ResourceAt((20 * telem.SecondTS).SpanRange(1)))).
				To(BeIdenticalTo(b.Resource()))
		})

		It("Should return false when no region reaches the range", func() {
			MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(s.ResourceAt((5 * telem.SecondTS).SpanRange(1))).To(BeNil())
		})

		It("Should wait for a region that is opening", func() {
			release := make(chan struct{})
			cfg, started := opening(release, open)
			first := make(chan *claim.Claim[*int], 1)
			go func() {
				defer GinkgoRecover()
				first <- MustSucceed(s.Open(cfg))
			}()
			Eventually(started).Should(BeClosed())
			found := make(chan *int, 1)
			go func() {
				defer GinkgoRecover()
				found <- MustBeOK(s.ResourceAt((15 * telem.SecondTS).SpanRange(1)))
			}()
			Consistently(found).ShouldNot(Receive())
			close(release)
			var c *claim.Claim[*int]
			Eventually(first).Should(Receive(&c))
			Eventually(found).Should(Receive(BeIdenticalTo(c.Resource())))
		})

		It("Should wait for a hold that the range reaches to release", func() {
			release := MustSucceed(
				s.Hold((10 * telem.SecondTS).Range(20 * telem.SecondTS)),
			)
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				Expect(s.ResourceAt((15 * telem.SecondTS).SpanRange(1))).To(BeNil())
			}()
			Consistently(done).ShouldNot(BeClosed())
			release()
			Eventually(done).Should(BeClosed())
		})
	})

	Describe("Idle", func() {
		idle := func(cfg claim.Config[*int]) claim.Config[*int] {
			cfg.Idle = true
			return cfg
		}

		It("Should hold no time until its first start", func() {
			c := MustSucceed(s.Open(idle(live(10 * telem.SecondTS))))
			tr := (15 * telem.SecondTS).Range(25 * telem.SecondTS)
			MustSucceed(s.Hold(tr))()
			Expect(s.ResourceAt(tr)).To(BeNil())
			b := MustSucceed(s.Open(bounded(20 * telem.SecondTS)))
			Expect(b.Reach(21 * telem.SecondTS)).To(Succeed())
			Expect(c.MoveStart(22 * telem.SecondTS)).To(Succeed())
			Expect(s.Hold(tr)).Error().To(MatchError(claim.ErrHeld))
			Expect(MustBeOK(s.ResourceAt((23 * telem.SecondTS).SpanRange(1)))).
				To(BeIdenticalTo(c.Resource()))
			Expect(b.Reach(23 * telem.SecondTS)).To(MatchError(claim.ErrHeld))
		})

		It("Should share its region with each claim that is not bounded", func() {
			first := MustSucceed(s.Open(idle(live(10 * telem.SecondTS))))
			second := MustSucceed(s.Open(idle(live(20 * telem.SecondTS))))
			started := MustSucceed(s.Open(live(30 * telem.SecondTS)))
			late := MustSucceed(s.Open(idle(live(5 * telem.SecondTS))))
			for _, c := range []*claim.Claim[*int]{second, started, late} {
				Expect(c.Resource()).To(BeIdenticalTo(first.Resource()))
			}
			MustSucceed(s.Hold((10 * telem.SecondTS).Range(30 * telem.SecondTS)))()
			Expect(s.Hold((30 * telem.SecondTS).SpanRange(1))).Error().
				To(MatchError(claim.ErrHeld))
		})

		It("Should open on a hold and wait for it at the first start", func() {
			release := MustSucceed(
				s.Hold((10 * telem.SecondTS).Range(20 * telem.SecondTS)),
			)
			c := MustSucceed(s.Open(idle(live(15 * telem.SecondTS))))
			moved := make(chan error, 1)
			go func() { moved <- c.MoveStart(15 * telem.SecondTS) }()
			Consistently(moved).ShouldNot(Receive())
			release()
			Eventually(moved).Should(Receive(BeNil()))
			Expect(s.Hold((15 * telem.SecondTS).SpanRange(1))).Error().
				To(MatchError(claim.ErrHeld))
		})

		It("Should stay idle when its first start reaches a region", func() {
			cfg := live(1 * telem.SecondTS)
			cfg.TimeRange.End = 10 * telem.SecondTS
			MustSucceed(s.Open(cfg))
			c := MustSucceed(s.Open(idle(live(20 * telem.SecondTS))))
			Expect(c.MoveStart(5 * telem.SecondTS)).To(MatchError(claim.ErrHeld))
			MustSucceed(s.Hold((20 * telem.SecondTS).Range(30 * telem.SecondTS)))()
			Expect(c.MoveStart(20 * telem.SecondTS)).To(Succeed())
		})

		It(
			"Should cover one nanosecond from the first start of a bounded claim",
			func() {
				l := MustSucceed(s.Open(live(20 * telem.SecondTS)))
				b := MustSucceed(s.Open(idle(bounded(30 * telem.SecondTS))))
				Expect(b.Resource()).ToNot(BeIdenticalTo(l.Resource()))
				Expect(b.Reach(40 * telem.SecondTS)).To(Succeed())
				Expect(b.MoveStart(30 * telem.SecondTS)).To(MatchError(claim.ErrHeld))
				Expect(b.MoveStart(10 * telem.SecondTS)).To(Succeed())
				MustSucceed(
					s.Hold((10*telem.SecondTS + 1).Range(11 * telem.SecondTS)),
				)()
				Expect(b.Reach(11 * telem.SecondTS)).To(Succeed())
				Expect(
					s.Hold((10 * telem.SecondTS).Range(11 * telem.SecondTS)),
				).Error().
					To(MatchError(claim.ErrHeld))
			},
		)

		It("Should take the start of a claim that calls Start", func() {
			first := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
			second := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
			Expect(first.Start(20 * telem.SecondTS)).To(Succeed())
			Expect(second.Start(30 * telem.SecondTS)).To(Succeed())
			MustSucceed(s.Hold((10 * telem.SecondTS).Range(20 * telem.SecondTS)))()
			Expect(s.Hold((20 * telem.SecondTS).SpanRange(1))).Error().
				To(MatchError(claim.ErrHeld))
		})

		It("Should wait for a hold at Start", func() {
			release := MustSucceed(
				s.Hold((10 * telem.SecondTS).Range(20 * telem.SecondTS)),
			)
			c := MustSucceed(s.Open(idle(live(15 * telem.SecondTS))))
			started := make(chan error, 1)
			go func() { started <- c.Start(15 * telem.SecondTS) }()
			Consistently(started).ShouldNot(Receive())
			release()
			Eventually(started).Should(Receive(BeNil()))
		})

		It("Should hold no time again after Idle", func() {
			first := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
			second := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
			Expect(first.MoveStart(10 * telem.SecondTS)).To(Succeed())
			Expect(first.Idle()).To(BeTrue())
			tr := (10 * telem.SecondTS).Range(30 * telem.SecondTS)
			MustSucceed(s.Hold(tr))()
			Expect(second.MoveStart(20 * telem.SecondTS)).To(Succeed())
			Expect(s.Hold(tr)).Error().To(MatchError(claim.ErrHeld))
		})

		It("Should keep its time at Idle while another claim has a start", func() {
			first := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
			second := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
			opened := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			tr := (10 * telem.SecondTS).SpanRange(1)
			Expect(first.Idle()).To(BeFalse())
			Expect(s.Hold(tr)).Error().To(MatchError(claim.ErrHeld))
			Expect(second.Start(15 * telem.SecondTS)).To(Succeed())
			Expect(opened.Idle()).To(BeFalse())
			Expect(s.Hold(tr)).Error().To(MatchError(claim.ErrHeld))
			Expect(opened.Release(func(*int) error { return nil })).To(Succeed())
			Expect(second.Idle()).To(BeTrue())
			MustSucceed(s.Hold(tr))()
		})

		It(
			"Should run UseLater at once, or at the end of the Use of another claim",
			func() {
				user := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
				closing := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
				ran := 0
				closing.UseLater(func(*int) { ran++ })
				Expect(ran).To(Equal(1))
				Expect(user.MoveStart(10 * telem.SecondTS)).To(Succeed())
				Expect(user.Use(func(*int) error {
					closing.UseLater(func(*int) {
						ran++
						Expect(closing.Idle()).To(BeTrue())
					})
					Expect(
						closing.Release(func(*int) error { return nil }),
					).To(Succeed())
					Expect(ran).To(Equal(1))
					return nil
				})).To(Succeed())
				Expect(ran).To(Equal(2))
				MustSucceed(s.Hold((10 * telem.SecondTS).SpanRange(1)))()
			},
		)

		It(
			"Should hold no time after the release of the only claim with a start",
			func() {
				noClose := func(*int) error { return nil }
				tr := (10 * telem.SecondTS).Range(30 * telem.SecondTS)
				last := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
				opened := MustSucceed(s.Open(live(10 * telem.SecondTS)))
				Expect(opened.Release(noClose)).To(Succeed())
				MustSucceed(s.Hold(tr))()
				started := MustSucceed(s.Open(idle(live(1 * telem.SecondTS))))
				Expect(started.Start(10 * telem.SecondTS)).To(Succeed())
				Expect(started.Release(noClose)).To(Succeed())
				MustSucceed(s.Hold(tr))()
				moved := MustSucceed(s.Open(live(10 * telem.SecondTS)))
				Expect(moved.MoveStart(20 * telem.SecondTS)).To(Succeed())
				Expect(moved.Release(noClose)).To(Succeed())
				Expect(s.Hold(tr)).Error().To(MatchError(claim.ErrHeld))
				Expect(last.Release(noClose)).To(Succeed())
			},
		)
	})

	Describe("MoveStart and Reach", func() {
		It("Should free the time before a moved start", func() {
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(c.MoveStart(20 * telem.SecondTS)).To(Succeed())
			MustSucceed(s.Hold((10 * telem.SecondTS).Range(20 * telem.SecondTS)))
		})

		It("Should refuse a reach into a hold", func() {
			c := MustSucceed(s.Open(bounded(10 * telem.SecondTS)))
			MustSucceed(s.Hold((20 * telem.SecondTS).Range(30 * telem.SecondTS)))
			Expect(c.Reach(25 * telem.SecondTS)).
				To(invalid("1970-01-01T00:00:20Z - :25 (5s)"))
		})

		It("Should not move the start of a bounded claim forward", func() {
			c := MustSucceed(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
				Bounded:   true,
			}))
			Expect(c.MoveStart(15 * telem.SecondTS)).To(Succeed())
			Expect(MustBeOK(s.ResourceAt((10 * telem.SecondTS).SpanRange(1)))).
				To(BeIdenticalTo(c.Resource()))
		})

		DescribeTable(
			"Should not move the start to or past the end of the region",
			func(start telem.TimeStamp) {
				c := MustSucceed(s.Open(claim.Config[*int]{
					Open:      open,
					TimeRange: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
				}))
				Expect(c.MoveStart(start)).To(Succeed())
				Expect(MustBeOK(s.ResourceAt((15 * telem.SecondTS).SpanRange(1)))).
					To(BeIdenticalTo(c.Resource()))
			},
			Entry("at the end", 20*telem.SecondTS),
			Entry("past the end", 25*telem.SecondTS),
		)

		It("Should not move the end back when the region already reaches it", func() {
			c := MustSucceed(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
			}))
			Expect(c.Reach(15 * telem.SecondTS)).To(Succeed())
			Expect(MustBeOK(s.ResourceAt((18 * telem.SecondTS).SpanRange(1)))).
				To(BeIdenticalTo(c.Resource()))
		})

		It("Should move the start of a region back", func() {
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(c.MoveStart(5 * telem.SecondTS)).To(Succeed())
			Expect(MustBeOK(s.ResourceAt((5 * telem.SecondTS).SpanRange(1)))).
				To(BeIdenticalTo(c.Resource()))
			d := MustSucceed(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (5 * telem.SecondTS).Range(7 * telem.SecondTS),
			}))
			Expect(d.Resource()).To(BeIdenticalTo(c.Resource()))
			Expect(opened).To(Equal(1))
		})

		It("Should refuse a move back that reaches a hold", func() {
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			MustSucceed(s.Hold((5 * telem.SecondTS).Range(8 * telem.SecondTS)))
			Expect(c.MoveStart(6 * telem.SecondTS)).
				To(invalid("1970-01-01T00:00:06Z - :08 (2s)"))
		})

		It("Should refuse a move back that reaches another region", func() {
			MustSucceed(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (5 * telem.SecondTS).Range(8 * telem.SecondTS),
			}))
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			Expect(c.MoveStart(6 * telem.SecondTS)).
				To(invalid("1970-01-01T00:00:06Z - :08 (2s)"))
		})

		It("Should grow a bounded claim until it reaches another region", func() {
			c := MustSucceed(s.Open(bounded(10 * telem.SecondTS)))
			Expect(c.Reach(15 * telem.SecondTS)).To(Succeed())
			MustSucceed(s.Open(claim.Config[*int]{
				Open:      open,
				TimeRange: (20 * telem.SecondTS).Range(30 * telem.SecondTS),
				Bounded:   true,
			}))
			Expect(c.Reach(25 * telem.SecondTS)).
				To(invalid("1970-01-01T00:00:20Z - :25 (5s)"))
		})
	})

	Describe("Release", func() {
		It("Should close the resource only at the release of the last claim of its "+
			"region", func() {
			a := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			b := MustSucceed(s.Open(live(20 * telem.SecondTS)))
			var closed []*int
			closeLast := func(r *int) error {
				closed = append(closed, r)
				return nil
			}
			Expect(a.Release(closeLast)).To(Succeed())
			Expect(closed).To(BeEmpty())
			Expect(b.Release(closeLast)).To(Succeed())
			Expect(closed).To(HaveExactElements(HaveValue(Equal(1))))
			Expect(s.ResourceAt((15 * telem.SecondTS).SpanRange(1))).To(BeNil())
		})

		It("Should return the error of the close and remove the region", func() {
			a := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			failure := errors.New("close failed")
			Expect(a.Release(func(*int) error { return failure })).
				To(MatchError(failure))
			Expect(s.ResourceAt((15 * telem.SecondTS).SpanRange(1))).To(BeNil())
		})

		DescribeTable(
			"Should keep a caller off the range of a region until its last claim "+
				"closes the resource",
			func(reach func(telem.TimeRange)) {
				a := MustSucceed(s.Open(live(10 * telem.SecondTS)))
				var (
					entered = make(chan struct{})
					release = make(chan struct{})
					closed  = make(chan struct{})
					reached = make(chan struct{})
				)
				go func() {
					defer GinkgoRecover()
					Expect(a.Release(func(*int) error {
						close(entered)
						<-release
						return nil
					})).To(Succeed())
					close(closed)
				}()
				Eventually(entered).Should(BeClosed())
				go func() {
					defer GinkgoRecover()
					reach((15 * telem.SecondTS).SpanRange(1))
					close(reached)
				}()
				Consistently(reached).ShouldNot(BeClosed())
				close(release)
				Eventually(closed).Should(BeClosed())
				Eventually(reached).Should(BeClosed())
			},
			Entry("Open", func(tr telem.TimeRange) {
				c := MustSucceed(s.Open(claim.Config[*int]{Open: open, TimeRange: tr}))
				Expect(c.Resource()).To(HaveValue(Equal(2)))
				Expect(c.Release(func(*int) error { return nil })).To(Succeed())
			}),
			Entry("Hold", func(tr telem.TimeRange) {
				MustSucceed(s.Hold(tr))()
			}),
			Entry("ResourceAt", func(tr telem.TimeRange) {
				Expect(s.ResourceAt(tr)).To(BeNil())
			}),
		)

		It("Should keep a caller off the time range that the last claim reaches while "+
			"it closes the resource", func() {
			c := MustSucceed(s.Open(bounded(10 * telem.SecondTS)))
			var (
				grown   = make(chan struct{})
				release = make(chan struct{})
				closed  = make(chan struct{})
				held    = make(chan struct{})
			)
			go func() {
				defer GinkgoRecover()
				Expect(c.Release(func(*int) error {
					Expect(c.Reach(20 * telem.SecondTS)).To(Succeed())
					close(grown)
					<-release
					return nil
				})).To(Succeed())
				close(closed)
			}()
			Eventually(grown).Should(BeClosed())
			go func() {
				defer GinkgoRecover()
				MustSucceed(s.Hold((15 * telem.SecondTS).SpanRange(1)))()
				close(held)
			}()
			Consistently(held).ShouldNot(BeClosed())
			close(release)
			Eventually(closed).Should(BeClosed())
			Eventually(held).Should(BeClosed())
		})
	})

	Describe("Use", func() {
		It("Should return the error of f", func() {
			c := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			failure := errors.New("use failed")
			Expect(c.Use(func(*int) error { return failure })).To(MatchError(failure))
		})

		It("Should hold back a holder while another uses the resource", func() {
			a := MustSucceed(s.Open(live(10 * telem.SecondTS)))
			b := MustSucceed(s.Open(live(20 * telem.SecondTS)))
			var (
				entered = make(chan struct{})
				release = make(chan struct{})
				done    = make(chan struct{})
			)
			go func() {
				defer GinkgoRecover()
				Expect(a.Use(func(*int) error {
					close(entered)
					<-release
					return nil
				})).To(Succeed())
			}()
			Eventually(entered).Should(BeClosed())
			go func() {
				defer GinkgoRecover()
				Expect(b.Use(func(*int) error {
					close(done)
					return nil
				})).To(Succeed())
			}()
			Consistently(done).ShouldNot(BeClosed())
			close(release)
			Eventually(done).Should(BeClosed())
		})
	})
})
