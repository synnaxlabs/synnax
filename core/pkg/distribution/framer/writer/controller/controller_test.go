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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// key is the channel of the controllers in these specs.
const key channel.Key = 1

func baseConfig() controller.GateConfig {
	return controller.GateConfig{
		Subject:   control.Subject{Key: "test", Name: "test"},
		TimeRange: telem.TimeRangeMax,
		Authority: control.AuthorityAbsolute,
	}
}

var _ = Describe("Control", func() {
	var (
		c   *controller.Controller
		cfg = controller.Config{Key: key, Concurrency: control.ConcurrencyExclusive}
	)
	JustBeforeEach(func() {
		c = MustSucceed(controller.New(cfg))
	})

	Describe("New", func() {
		It("Should require the key of the channel", func() {
			Expect(controller.New(controller.Config{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("key: must be non-zero")),
			))
		})
	})

	Context("Exclusive", func() {
		BeforeEach(func() {
			cfg.Concurrency = control.ConcurrencyExclusive
		})

		Describe("OpenGate", func() {
			It(
				"Should create a new region if the time range is not controller",
				func() {
					cfg := baseConfig()
					g, t := MustSucceed2(c.OpenGate(cfg))
					Expect(t.Occurred()).To(BeTrue())
					Expect(t.IsAcquire()).To(BeTrue())
					Expect(g).ToNot(BeNil())
					Expect(t.To.Authority).To(Equal(control.AuthorityAbsolute))
					Expect(t.To.Subject.Key).To(Equal("test"))
					Expect(t.To.Subject.Name).To(Equal("test"))
				},
			)

			It(
				"Should not create a new region if the time range is already in the controller",
				func() {
					cfg1 := baseConfig()
					cfg1.TimeRange = telem.NewRangeSeconds(1, 5)
					cfg1.Subject.Key = "test1"
					g1, t1 := MustSucceed2(c.OpenGate(cfg1))
					Expect(g1).ToNot(BeNil())
					Expect(t1.IsAcquire()).To(BeTrue())

					By("Not creating a new region when the time range is identical")
					cfg2 := baseConfig()
					cfg2.TimeRange = telem.NewRangeSeconds(1, 5)
					cfg2.Subject.Key = "test2"
					g2, t2 := MustSucceed2(c.OpenGate(cfg2))
					Expect(g2).ToNot(BeNil())
					Expect(t2.Occurred()).To(BeFalse())

					By("Not creating a new region when the time ranges overlap")
					cfg3 := baseConfig()
					cfg3.TimeRange = telem.NewRangeSeconds(1, 10)
					cfg3.Subject.Key = "test3"
					g3, t3 := MustSucceed2(c.OpenGate(cfg3))
					Expect(g3).ToNot(BeNil())
					Expect(t3.Occurred()).To(BeFalse())
				},
			)

			It(
				"Should return an error if the gate overlaps with multiple regions",
				func() {
					cfg1 := baseConfig()
					cfg1.TimeRange = telem.NewRangeSeconds(1, 5)
					cfg1.Subject.Key = "test1"
					g1, t1 := MustSucceed2(c.OpenGate(cfg1))
					Expect(g1).ToNot(BeNil())
					Expect(t1.IsAcquire()).To(BeTrue())

					cfg2 := baseConfig()
					cfg2.TimeRange = telem.NewRangeSeconds(5, 10)
					cfg2.Subject.Key = "test2"
					g2, t2 := MustSucceed2(c.OpenGate(cfg2))
					Expect(g2).ToNot(BeNil())
					Expect(t2.IsAcquire()).To(BeTrue())

					cfg3 := baseConfig()
					cfg3.TimeRange = telem.NewRangeSeconds(0, 20)
					cfg3.Subject.Key = "test3"
					g3, t3, err := c.OpenGate(cfg3)
					Expect(g3).To(BeNil())
					Expect(t3.Occurred()).To(BeFalse())
					Expect(
						err,
					).To(MatchError(ContainSubstring("encountered multiple control regions")))
				},
			)

			It(
				"Should return an error if the caller attempts to register a duplicate control subject",
				func() {
					cfg := baseConfig()
					g, t := MustSucceed2(c.OpenGate(cfg))
					Expect(t.Occurred()).To(BeTrue())
					Expect(g).ToNot(BeNil())
					g, t, err := c.OpenGate(cfg)
					Expect(err).To(MatchError(validate.ErrValidation))
					Expect(
						err,
					).To(MatchError(ContainSubstring("control subject [test]<test> is already registered in the region")))
					Expect(t.Occurred()).To(BeFalse())
					Expect(g).To(BeNil())
				},
			)

			It(
				"Should return an error if the user tries to create a gate with a zero time range",
				func() {
					cfg := baseConfig()
					cfg.TimeRange = telem.TimeRange{}
					g, t, err := c.OpenGate(cfg)
					Expect(
						err,
					).To(MatchError(ContainSubstring("time_range: must be non-zero")))
					Expect(t.Occurred()).To(BeFalse())
					Expect(g).To(BeNil())
				},
			)

			It(
				"Should return an error if the resource subject key is an empty string",
				func() {
					cfg := baseConfig()
					cfg.Subject.Key = ""
					g, t, err := c.OpenGate(cfg)
					Expect(
						err,
					).To(MatchError(ContainSubstring("subject.key: required")))
					Expect(t.Occurred()).To(BeFalse())
					Expect(g).To(BeNil())
				},
			)

			Describe("ErrOnControlled", func() {
				It(
					"Should take control when there are no other gates in the region",
					func() {
						By("Getting an absolute gate on an uncontrolled region")
						cfg1 := baseConfig()
						cfg1.Subject.Key = "g1"
						cfg1.ErrIfControlled = new(true)
						g1, t := MustSucceed2(c.OpenGate(cfg1))
						Expect(t.Occurred()).To(BeTrue())
						Expect(g1.Authorize()).To(Succeed())

						By("Creating another gate on that region")
						cfg2 := baseConfig()
						cfg2.Subject.Key = "g2"
						cfg2.Authority = control.AuthorityAbsolute
						g2, t := MustSucceed2(c.OpenGate(cfg2))
						Expect(t.Occurred()).To(BeFalse())
						Expect(g1.Authorize()).To(Succeed())
						Expect(g2.Authorize()).
							To(MatchError(control.ErrUnauthorized))
					},
				)

				It("Should fail when there is another gate in the region", func() {
					cfg1 := baseConfig()
					cfg1.Subject.Key = "g1"
					cfg1.Authority = 0
					cfg1.ErrIfControlled = new(true)
					g, t := MustSucceed2(c.OpenGate(cfg1))
					Expect(t.Occurred()).To(BeTrue())
					Expect(g.Authorize()).To(Succeed())
					cfg2 := baseConfig()
					cfg2.Subject.Key = "g2"
					cfg2.Authority = 0
					cfg2.ErrIfControlled = new(true)
					g1, t, err := c.OpenGate(cfg2)
					Expect(t.Occurred()).To(BeFalse())
					Expect(g1).To(BeNil())
					Expect(t.Occurred()).To(BeFalse())
					Expect(
						err,
					).To(MatchError(ContainSubstring("cannot access time range")))
				})
			})

			It(
				"Should report whether a gate has control, as transfers move it",
				func() {
					low := baseConfig()
					low.Subject.Key = "low"
					low.Authority = 1
					high := baseConfig()
					high.Subject.Key = "high"
					high.Authority = 2
					g1, _ := MustSucceed2(c.OpenGate(low))
					Expect(g1.Authorized()).To(BeTrue())
					g2, _ := MustSucceed2(c.OpenGate(high))
					Expect(g2.Authorized()).To(BeTrue())
					Expect(g1.Authorized()).To(BeFalse())
					g2.Release()
					Expect(g1.Authorized()).To(BeTrue())
					Expect(g2.Authorized()).To(BeFalse())
					g1.Release()
				},
			)

			Describe("ErrOnUnauthorizedOpen", func() {
				It("Should return nil if gate is err on open", func() {
					cfg := baseConfig()
					cfg.Authority = 0
					cfg.ErrOnUnauthorizedOpen = new(true)
					g, t := MustSucceed2(c.OpenGate(cfg))
					Expect(t.Occurred()).To(BeTrue())
					Expect(t.IsAcquire()).To(BeTrue())
					Expect(g).ToNot(BeNil())
				})

				It(
					"Should return an error if a higher priority gate is already open",
					func() {
						cfg1 := baseConfig()
						cfg1.Subject.Key = "g1"
						cfg1.Authority = control.AuthorityAbsolute
						g1, t := MustSucceed2(c.OpenGate(cfg1))
						Expect(t.Occurred()).To(BeTrue())
						Expect(g1).ToNot(BeNil())

						cfg2 := baseConfig()
						cfg2.Subject.Key = "g2"
						cfg2.Authority = control.AuthorityAbsolute - 1
						cfg2.ErrOnUnauthorizedOpen = new(true)
						g2, t, err := c.OpenGate(cfg2)
						Expect(t.Occurred()).To(BeFalse())
						Expect(g2).To(BeNil())
						Expect(err).To(MatchError(control.ErrUnauthorized))
					},
				)

				It("Should not grow the region when the gate fails to open", func() {
					cfg1 := baseConfig()
					cfg1.Subject.Key = "g1"
					cfg1.TimeRange = telem.NewRangeSeconds(10, 20)
					MustSucceed2(c.OpenGate(cfg1))

					cfg2 := baseConfig()
					cfg2.Subject.Key = "g2"
					cfg2.TimeRange = telem.NewRangeSeconds(15, 100)
					cfg2.Authority = control.AuthorityAbsolute - 1
					cfg2.ErrOnUnauthorizedOpen = new(true)
					Expect(c.OpenGate(cfg2)).Error().
						To(MatchError(control.ErrUnauthorized))

					cfg3 := baseConfig()
					cfg3.Subject.Key = "g3"
					cfg3.TimeRange = telem.NewRangeSeconds(50, 60)
					cfg3.ErrIfControlled = new(true)
					g3, _ := MustSucceed2(c.OpenGate(cfg3))
					g3.Release()
				})
			})
		})

		Describe("Authorization, Transfer, and Release", func() {
			Context("One Gate", func() {
				It("Should authorize the gate with absolute control", func() {
					cfg := baseConfig()
					g, t := MustSucceed2(c.OpenGate(cfg))
					Expect(t.Occurred()).To(BeTrue())
					Expect(t.IsAcquire()).To(BeTrue())
					Expect(g.Authorize()).To(Succeed())
				})

				It("Should authorize the gate with 0 control", func() {
					cfg := baseConfig()
					cfg.Authority = 0
					g, t := MustSucceed2(c.OpenGate(cfg))
					Expect(t.Occurred()).To(BeTrue())
					Expect(t.IsAcquire()).To(BeTrue())
					Expect(g.Authorize()).To(Succeed())
				})

				It(
					"Should return false for authorize after the gate has been released",
					func() {
						cfg := baseConfig()
						g, t := MustSucceed2(c.OpenGate(cfg))
						Expect(t.IsAcquire()).To(BeTrue())
						t = g.Release()
						Expect(t.Occurred()).To(BeTrue())
						Expect(g.Authorize()).To(MatchError(control.ErrUnauthorized))
					},
				)

				It(
					"Should delete a region when all gates from that region are removed",
					func() {
						cfg1 := baseConfig()
						g, t := MustSucceed2(c.OpenGate(cfg1))
						Expect(t.Occurred()).To(BeTrue())
						t = g.Release()
						Expect(t.Occurred()).To(BeTrue())
						Expect(t.To).To(BeNil())

						cfg2 := baseConfig()
						g2, t2 := MustSucceed2(c.OpenGate(cfg2))
						Expect(t2.Occurred()).To(BeTrue())
						Expect(t2.IsAcquire()).To(BeTrue())
						Expect(g2.Authorize()).To(Succeed())
					},
				)
			})

			Context("Two Gates", func() {
				Describe("Open", func() {
					Context("Open gate 2 with lower authority", func() {
						Specify("The first gate should maintain control", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							g1, t := MustSucceed2(c.OpenGate(cfg1))
							Expect(t.Occurred()).To(BeTrue())
							Expect(t.From).To(BeNil())
							Expect(t.To).ToNot(BeNil())
							Expect(t.To.Subject.Key).To(Equal("g1"))

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute - 1
							g2, t2 := MustSucceed2(c.OpenGate(cfg2))
							Expect(t2.Occurred()).To(BeFalse())
							Expect(g1.Authorize()).To(Succeed())
							Expect(g2.Authorize()).
								To(MatchError(control.ErrUnauthorized))
						})
					})

					Context("Open gate 2 with equal authority", func() {
						Specify("The first gate should maintain control", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							cfg1.Authority = control.AuthorityAbsolute
							g1, t := MustSucceed2(c.OpenGate(cfg1))
							Expect(t.Occurred()).To(BeTrue())

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute
							g2, t := MustSucceed2(c.OpenGate(cfg2))
							Expect(t.Occurred()).To(BeFalse())
							Expect(t.Occurred()).To(BeFalse())

							Expect(g1.Authorize()).To(Succeed())
							Expect(g2.Authorize()).
								To(MatchError(control.ErrUnauthorized))
						})
					})

					Context("Open gate 2 with higher authority", func() {
						Specify("The second gate should take control", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							cfg1.Authority = control.AuthorityAbsolute - 1
							g1, t := MustSucceed2(c.OpenGate(cfg1))
							Expect(t.Occurred()).To(BeTrue())

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute
							g2, t := MustSucceed2(c.OpenGate(cfg2))
							Expect(t.Occurred()).To(BeTrue())
							Expect(t.From).ToNot(BeNil())
							Expect(t.To).ToNot(BeNil())
							Expect(t.From.Subject.Key).To(Equal("g1"))
							Expect(t.To.Subject.Key).To(Equal("g2"))

							Expect(g1.Authorize()).
								To(MatchError(control.ErrUnauthorized))
							Expect(g2.Authorize()).To(Succeed())
						})
					})
				})

				Describe("SetAuthority", func() {
					Context(
						"Open gate 2 with lower authority, raise authority to higher than gate 1",
						func() {
							It("Should transfer authority to gate 2", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute - 1
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 2
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))

								t = g2.SetAuthority(control.AuthorityAbsolute)
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From.Subject.Key).To(Equal("g1"))
								Expect(t.To.Subject.Key).To(Equal("g2"))

								Expect(g2.Authorize()).To(Succeed())
								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
							})
						},
					)

					Context(
						"Open gate 2 with lower authority, raise authority to equal to gate 1",
						func() {
							It("Should not transfer authority to gate 2", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())
								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 1
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())
								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								t = g1.SetAuthority(control.AuthorityAbsolute - 1)
								Expect(t.Occurred()).To(BeTrue())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g1.Authorize()).To(Succeed())
							})
						},
					)

					Context(
						"Open gate 2 with higher authority, lower authority to equal than gate 1",
						func() {
							It("Should transfer authority back to gate 1", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute - 1
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeTrue())

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())
								t = g2.SetAuthority(control.AuthorityAbsolute - 1)
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From.Subject.Key).To(Equal("g2"))
								Expect(t.To.Subject.Key).To(Equal("g1"))
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g1.Authorize()).To(Succeed())
							})
						},
					)

					Context(
						"Open gate 2 with higher authority, lower authority to lower than gate 1",
						func() {
							It("Should transfer control to gate 1", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 1
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))

								t = g1.SetAuthority(control.AuthorityAbsolute - 2)
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From.Subject.Key).To(Equal("g1"))
								Expect(t.To.Subject.Key).To(Equal("g2"))

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())
							})
						},
					)
				})

				Describe("Release", func() {
					Context("Open gate 2 with lower authority, release gate 1", func() {
						It("Should transfer control to gate 2", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							cfg1.Authority = control.AuthorityAbsolute
							g1, t := MustSucceed2(c.OpenGate(cfg1))
							Expect(t.Occurred()).To(BeTrue())

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute - 1
							g2, t := MustSucceed2(c.OpenGate(cfg2))
							Expect(t.Occurred()).To(BeFalse())

							Expect(g1.Authorize()).To(Succeed())
							Expect(g2.Authorize()).
								To(MatchError(control.ErrUnauthorized))

							t = g1.Release()
							Expect(t.Occurred()).To(BeTrue())
							Expect(t.From).ToNot(BeNil())
							Expect(t.To).ToNot(BeNil())
							Expect(g1.Authorize()).
								To(MatchError(control.ErrUnauthorized))
						})
					})

					Context("Open gate 2 with equal authority, release gate 1", func() {
						It("Should transfer control to gate 2", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							cfg1.Authority = control.AuthorityAbsolute
							g1, t := MustSucceed2(c.OpenGate(cfg1))
							Expect(t.Occurred()).To(BeTrue())

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute
							g2, t := MustSucceed2(c.OpenGate(cfg2))
							Expect(t.Occurred()).To(BeFalse())

							Expect(g1.Authorize()).To(Succeed())
							Expect(g2.Authorize()).
								To(MatchError(control.ErrUnauthorized))

							t = g1.Release()
							Expect(t.Occurred()).To(BeTrue())
							Expect(t.From).ToNot(BeNil())
							Expect(t.To).ToNot(BeNil())
						})
					})

					Context(
						"Open gate 2 with higher authority, release gate 1",
						func() {
							Specify("Gate 2 should remain in control", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute - 1
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeTrue())

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())

								t = g1.Release()
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())
							})
						},
					)

					Context(
						"Open gate 1 with higher authority, transfer control to gate 2, release gate 1",
						func() {
							Specify("Gate 2 should remain in control", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute - 1
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 2
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))

								t = g2.SetAuthority(control.AuthorityAbsolute)
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From).ToNot(BeNil())
								Expect(t.To).ToNot(BeNil())

								t = g1.Release()
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())
							})
						},
					)

					Context("Release both gates", func() {
						It("Should transfer control to the first gate", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							cfg1.Authority = control.AuthorityAbsolute - 1
							g1, t := MustSucceed2(c.OpenGate(cfg1))
							Expect(t.Occurred()).To(BeTrue())

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute
							g2, t := MustSucceed2(c.OpenGate(cfg2))
							Expect(t.Occurred()).To(BeTrue())

							Expect(g1.Authorize()).
								To(MatchError(control.ErrUnauthorized))
							Expect(g2.Authorize()).To(Succeed())

							t = g1.Release()
							Expect(t.Occurred()).To(BeFalse())

							t = g2.Release()
							Expect(t.Occurred()).To(BeTrue())
							Expect(t.To).To(BeNil())
						})
					})

					Context("Set the authority of a released gate", func() {
						It("Should not transfer control to the released gate", func() {
							cfg1 := baseConfig()
							cfg1.Subject.Key = "g1"
							g1, _ := MustSucceed2(c.OpenGate(cfg1))

							cfg2 := baseConfig()
							cfg2.Subject.Key = "g2"
							cfg2.Authority = control.AuthorityAbsolute - 1
							g2, _ := MustSucceed2(c.OpenGate(cfg2))

							g1.Release()
							t := g1.SetAuthority(control.AuthorityAbsolute)
							Expect(t.Occurred()).To(BeFalse())
							Expect(g2.Authorize()).To(Succeed())
						})

						It("Should do nothing when the gate was the last", func() {
							cfg := baseConfig()
							g, _ := MustSucceed2(c.OpenGate(cfg))
							g.Release()
							Expect(g.SetAuthority(1).Occurred()).To(BeFalse())
						})
					})
				})
			})

			Context("Three Gates", func() {
				Context("Open gate 1 lowest, gate 2 medium, gate 3 highest", func() {
					It("Should transfer control to each subsequent gate", func() {
						cfg1 := baseConfig()
						cfg1.Subject.Key = "g1"
						cfg1.Authority = control.AuthorityAbsolute - 2
						g1, t := MustSucceed2(c.OpenGate(cfg1))
						Expect(t.Occurred()).To(BeTrue())
						Expect(t.IsAcquire()).To(BeTrue())
						Expect(t.From).To(BeNil())
						Expect(t.To).ToNot(BeNil())
						Expect(t.To.Subject.Key).To(Equal("g1"))

						cfg2 := baseConfig()
						cfg2.Subject.Key = "g2"
						cfg2.Authority = control.AuthorityAbsolute - 1
						g2, t := MustSucceed2(c.OpenGate(cfg2))
						Expect(t.Occurred()).To(BeTrue())
						Expect(t.From).ToNot(BeNil())
						Expect(t.To).ToNot(BeNil())
						Expect(t.From.Subject.Key).To(Equal("g1"))
						Expect(t.To.Subject.Key).To(Equal("g2"))

						Expect(g1.Authorize()).
							To(MatchError(control.ErrUnauthorized))
						Expect(g2.Authorize()).To(Succeed())

						cfg3 := baseConfig()
						cfg3.Subject.Key = "g3"
						cfg3.Authority = control.AuthorityAbsolute
						g3, t := MustSucceed2(c.OpenGate(cfg3))
						Expect(t.Occurred()).To(BeTrue())
						Expect(t.From).ToNot(BeNil())
						Expect(t.To).ToNot(BeNil())
						Expect(t.From.Subject.Key).To(Equal("g2"))
						Expect(t.To.Subject.Key).To(Equal("g3"))

						Expect(g1.Authorize()).
							To(MatchError(control.ErrUnauthorized))
						Expect(g2.Authorize()).
							To(MatchError(control.ErrUnauthorized))
						Expect(g3.Authorize()).To(Succeed())
					})
				})

				Context("Open gate 1 highest, gate 2 medium, gate 3 lowest", func() {
					Specify("Gate 1 should remain in control", func() {
						cfg1 := baseConfig()
						cfg1.Subject.Key = "g1"
						cfg1.Authority = control.AuthorityAbsolute
						g1, t := MustSucceed2(c.OpenGate(cfg1))
						Expect(t.Occurred()).To(BeTrue())
						Expect(t.IsAcquire()).To(BeTrue())
						Expect(t.From).To(BeNil())
						Expect(t.To).ToNot(BeNil())
						Expect(t.To.Subject.Key).To(Equal("g1"))

						cfg2 := baseConfig()
						cfg2.Subject.Key = "g2"
						cfg2.Authority = control.AuthorityAbsolute - 1
						g2, t := MustSucceed2(c.OpenGate(cfg2))
						Expect(t.Occurred()).To(BeFalse())

						Expect(g1.Authorize()).To(Succeed())
						Expect(g2.Authorize()).
							To(MatchError(control.ErrUnauthorized))

						cfg3 := baseConfig()
						cfg3.Subject.Key = "g3"
						cfg3.Authority = control.AuthorityAbsolute - 2
						g3, t := MustSucceed2(c.OpenGate(cfg3))
						Expect(t.Occurred()).To(BeFalse())

						Expect(g1.Authorize()).To(Succeed())
						Expect(g2.Authorize()).
							To(MatchError(control.ErrUnauthorized))
						Expect(g3.Authorize()).
							To(MatchError(control.ErrUnauthorized))
					})
				})

				Describe("Release", func() {
					Context(
						"Open gate 1 highest, gate 2 then gate 3 equal, release gate 1",
						func() {
							It("Should transfer control to gate 2", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 1
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())

								cfg3 := baseConfig()
								cfg3.Subject.Key = "g3"
								cfg3.Authority = control.AuthorityAbsolute - 1
								g3, t := MustSucceed2(c.OpenGate(cfg3))
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g3.Authorize()).
									To(MatchError(control.ErrUnauthorized))

								t = g1.Release()
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From).ToNot(BeNil())
								Expect(t.To).ToNot(BeNil())
								Expect(t.From.Subject.Key).To(Equal("g1"))
								Expect(t.To.Subject.Key).To(Equal("g2"))

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())
								Expect(g3.Authorize()).
									To(MatchError(control.ErrUnauthorized))
							})
						},
					)

					Context(
						"Open gate 1 highest, gate 2 lowest, gate 3 medium, release g1",
						func() {
							It("Should transfer control to gate 3", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 2
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())

								cfg3 := baseConfig()
								cfg3.Subject.Key = "g3"
								cfg3.Authority = control.AuthorityAbsolute - 1
								g3, t := MustSucceed2(c.OpenGate(cfg3))
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g3.Authorize()).
									To(MatchError(control.ErrUnauthorized))

								t = g1.Release()
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From).ToNot(BeNil())
								Expect(t.To).ToNot(BeNil())
								Expect(t.From.Subject.Key).To(Equal("g1"))
								Expect(t.To.Subject.Key).To(Equal("g3"))

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g3.Authorize()).To(Succeed())
							})
						},
					)

					Context(
						"Open gate 1 highest, gate 2 medium, gate 3 lowest, release g1",
						func() {
							It("Should transfer control to gate 2", func() {
								cfg1 := baseConfig()
								cfg1.Subject.Key = "g1"
								cfg1.Authority = control.AuthorityAbsolute
								g1, t := MustSucceed2(c.OpenGate(cfg1))
								Expect(t.Occurred()).To(BeTrue())

								cfg2 := baseConfig()
								cfg2.Subject.Key = "g2"
								cfg2.Authority = control.AuthorityAbsolute - 1
								g2, t := MustSucceed2(c.OpenGate(cfg2))
								Expect(t.Occurred()).To(BeFalse())

								cfg3 := baseConfig()
								cfg3.Subject.Key = "g3"
								cfg3.Authority = control.AuthorityAbsolute - 2
								g3, t := MustSucceed2(c.OpenGate(cfg3))
								Expect(t.Occurred()).To(BeFalse())

								Expect(g1.Authorize()).To(Succeed())
								Expect(g2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g3.Authorize()).
									To(MatchError(control.ErrUnauthorized))

								t = g1.Release()
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.From).ToNot(BeNil())
								Expect(t.To).ToNot(BeNil())
								Expect(t.From.Subject.Key).To(Equal("g1"))
								Expect(t.To.Subject.Key).To(Equal("g2"))

								Expect(g1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(g2.Authorize()).To(Succeed())
							})
						},
					)
				})
			})
		})

		Describe("Authority Transfer With SetAuthority", func() {
			Context(
				"Arc at authority 200, two schematics at authority 1, schematics take/release absolute control sequentially",
				func() {
					It(
						"Should always transfer control back to the highest-authority gate (Arc) when releasing absolute",
						func() {
							for i := range 50 {
								By(fmt.Sprintf("Iteration %d", i))
								innerC := MustSucceed(
									controller.New(controller.Config{
										Key:         key,
										Concurrency: control.ConcurrencyExclusive,
									}),
								)

								arcCfg := baseConfig()
								arcCfg.Subject.Key = "arc"
								arcCfg.Subject.Name = "arc"
								arcCfg.Authority = 200
								arc, t := MustSucceed2(innerC.OpenGate(arcCfg))
								Expect(t.IsAcquire()).To(BeTrue())

								sch1Cfg := baseConfig()
								sch1Cfg.Subject.Key = "schematic-1"
								sch1Cfg.Subject.Name = "schematic-1"
								sch1Cfg.Authority = 1
								sch1, _ := MustSucceed2(innerC.OpenGate(sch1Cfg))

								sch2Cfg := baseConfig()
								sch2Cfg.Subject.Key = "schematic-2"
								sch2Cfg.Subject.Name = "schematic-2"
								sch2Cfg.Authority = 1
								sch2, _ := MustSucceed2(innerC.OpenGate(sch2Cfg))

								// Arc should be in control (highest authority)
								Expect(arc.Authorize()).To(Succeed())

								// Schematic 1 takes then releases absolute
								sch1.SetAuthority(control.AuthorityAbsolute)
								t = sch1.SetAuthority(1)
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.To.Subject.Key).To(Equal("arc"))

								// Schematic 2 takes then releases absolute -
								// this is the critical step where the bug manifests
								sch2.SetAuthority(control.AuthorityAbsolute)
								t = sch2.SetAuthority(1)
								Expect(t.Occurred()).To(BeTrue())
								Expect(t.To.Subject.Key).To(Equal("arc"),
									fmt.Sprintf("iteration %d: control went to %s instead of arc", i, t.To.Subject.Key),
								)

								Expect(arc.Authorize()).To(Succeed())
								Expect(sch1.Authorize()).
									To(MatchError(control.ErrUnauthorized))
								Expect(sch2.Authorize()).
									To(MatchError(control.ErrUnauthorized))
							}
						},
					)
				},
			)
		})

		Describe("LeadingState", func() {
			It("Should return the leading state of the controller", func() {
				cfg1 := baseConfig()
				cfg1.Subject.Key = "test"
				cfg1.Subject.Name = "test"
				cfg1.Authority = control.AuthorityAbsolute
				g, t := MustSucceed2(c.OpenGate(cfg1))
				Expect(t.Occurred()).To(BeTrue())
				Expect(t.IsAcquire()).To(BeTrue())
				Expect(g).ToNot(BeNil())
				lead := c.LeadingState()
				Expect(lead).ToNot(BeNil())
				Expect(
					lead.Subject,
				).To(Equal(control.Subject{Key: "test", Name: "test"}))
				Expect(lead.Resource).To(Equal(key))
			})

			It("Should return nil when no gate is open", func() {
				Expect(c.LeadingState()).To(BeNil())
			})

			It("Should not race with concurrent gate open and release", func() {
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					defer GinkgoRecover()
					for i := range 50 {
						cfg := baseConfig()
						cfg.Subject.Key = fmt.Sprintf("subject-%d", i)
						g, _ := MustSucceed2(c.OpenGate(cfg))
						g.Release()
					}
				}()
				go func() {
					defer wg.Done()
					for range 500 {
						c.LeadingState()
					}
				}()
				wg.Wait()
			})
		})
	})

	Context("Shared Control", func() {
		BeforeEach(func() {
			cfg.Concurrency = control.ConcurrencyShared
		})
		It("Should authorize gate with the highest authority", func() {
			cfg1 := baseConfig()
			cfg1.Subject.Key = "g1"
			cfg1.Authority = control.AuthorityAbsolute
			g1, t := MustSucceed2(c.OpenGate(cfg1))
			Expect(t.Occurred()).To(BeTrue())

			cfg2 := baseConfig()
			cfg2.Subject.Key = "g2"
			cfg2.Authority = control.AuthorityAbsolute - 1
			g2, t := MustSucceed2(c.OpenGate(cfg2))
			Expect(t.Occurred()).To(BeFalse())

			Expect(g1.Authorize()).To(Succeed())
			Expect(g2.Authorize()).To(MatchError(control.ErrUnauthorized))
		})

		It("Should authorize gates with equal authority", func() {
			cfg1 := baseConfig()
			cfg1.Subject.Key = "g1"
			cfg1.Authority = control.AuthorityAbsolute
			g1, t := MustSucceed2(c.OpenGate(cfg1))

			Expect(t.Occurred()).To(BeTrue())
			cfg2 := baseConfig()
			cfg2.Subject.Key = "g2"
			cfg2.Authority = control.AuthorityAbsolute
			g2, t := MustSucceed2(c.OpenGate(cfg2))
			Expect(t.Occurred()).To(BeFalse())
			Expect(g1.Authorize()).To(Succeed())

			Expect(g2.Authorize()).To(Succeed())
		})
	})

	Context("Concurrent Open and Close", func() {
		BeforeEach(func() {
			cfg.Concurrency = control.ConcurrencyExclusive
		})

		It("Should not deadlock when opening and closing gates concurrently", func() {
			const (
				numGoroutines   = 10
				opsPerGoroutine = 200
			)
			var wg sync.WaitGroup
			wg.Add(numGoroutines)
			for i := range numGoroutines {
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					for j := range opsPerGoroutine {
						gateCfg := controller.GateConfig{
							Subject: control.Subject{
								Key:  fmt.Sprintf("g-%d-%d", i, j),
								Name: fmt.Sprintf("g-%d-%d", i, j),
							},
							TimeRange: telem.TimeRangeMax,
							Authority: control.AuthorityAbsolute,
						}
						g, _, err := c.OpenGate(gateCfg)
						if err != nil {
							continue
						}
						g.Release()
					}
				}()
			}
			done := make(chan struct{})
			go func() {
				wg.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				Fail(
					"Deadlock detected: concurrent open/close did not complete within 10 seconds",
				)
			}
		})
	})

	Describe("HolderAt", func() {
		It(
			"Should return the subject that controls the region of a time range",
			func() {
				low := baseConfig()
				low.Subject = control.Subject{Key: "low"}
				low.Authority = 1
				high := baseConfig()
				high.Subject = control.Subject{Key: "high"}
				high.Authority = 2
				gl, _ := MustSucceed2(c.OpenGate(low))
				gh, _ := MustSucceed2(c.OpenGate(high))
				subject, held, ok := c.HolderAt(low.TimeRange, control.Subject{})
				Expect(ok).To(BeTrue())
				Expect(subject.Key).To(Equal("high"))
				Expect(held).To(Equal(telem.TimeRangeMax))
				gh.Release()
				gl.Release()
				_, _, ok = c.HolderAt(low.TimeRange, control.Subject{})
				Expect(ok).To(BeFalse())
			},
		)
		It("Should skip a region that the caller has a gate in", func() {
			own := baseConfig()
			own.Subject = control.Subject{Key: "own"}
			own.TimeRange = telem.NewRangeSeconds(0, 10)
			other := baseConfig()
			other.Subject = control.Subject{Key: "other"}
			other.TimeRange = telem.NewRangeSeconds(20, 30)
			g1, _ := MustSucceed2(c.OpenGate(own))
			g2, _ := MustSucceed2(c.OpenGate(other))
			subject, held, ok := c.HolderAt(
				telem.NewRangeSeconds(5, 25),
				own.Subject,
			)
			Expect(ok).To(BeTrue())
			Expect(subject.Key).To(Equal("other"))
			Expect(held).To(Equal(telem.NewRangeSeconds(20, 30)))
			_, _, ok = c.HolderAt(telem.NewRangeSeconds(0, 10), own.Subject)
			Expect(ok).To(BeFalse())
			g2.Release()
			g1.Release()
		})
	})
})
