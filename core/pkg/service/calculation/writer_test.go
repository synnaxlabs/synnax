// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	acttestutil "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// expectDiagnostics expects err to hold the diagnostics of an expression that reads the
// missing channel, at the path of the expression.
func expectDiagnostics(err error) {
	GinkgoHelper()
	Expect(err).To(MatchError(ContainSubstring("missing")))
	_, ok := errors.AsType[*diagnostics.Diagnostics](err)
	Expect(ok).To(BeTrue(), "%v holds diagnostics", err)
	pathErr := MustBeOK(errors.AsType[validate.PathError](err))
	Expect(pathErr.Path).To(Equal([]string{"expression"}))
}

var _ = Describe("Writer", func() {
	var (
		node     disttestutil.Node
		groups   *group.Service
		channels *channel.Service
		statuses *status.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		statuses = MustSucceed(
			status.OpenService(ctx, status.ServiceConfig{DB: node.DB}),
		)
		DeferCleanup(func() { Expect(statuses.Close()).To(Succeed()) })
		groups = channeltestutil.OpenGroups(ctx, node.DB)
		channels = MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		DeferCleanup(func() { Expect(channels.Close()).To(Succeed()) })
		svc = MustSucceed(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channels,
		}))
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
	})

	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		channeltestutil.Create(ctx, node.DB, channels, &ch)
		return ch
	}
	createVirtual := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return createChannel(ctx, channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
		})
	}
	create := func(ctx SpecContext, c *calculation.Calculation) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, c)
		})
	}
	createdOf := func(
		rec *acttestutil.Recorder[channel.Key, channel.Action],
	) map[channel.Key]channel.Channel {
		created := make(map[channel.Key]channel.Channel)
		for _, batch := range rec.Snapshot() {
			for _, a := range batch.Actions {
				if a.Create != nil {
					created[batch.Key] = a.Create.Channel
				}
			}
		}
		return created
	}
	// announcedOf returns, by channel, each calculation that the batches of rec set, in
	// order, with nil for a set to none.
	announcedOf := func(
		rec *acttestutil.Recorder[channel.Key, channel.Action],
	) map[channel.Key][]*uuid.UUID {
		GinkgoHelper()
		announced := make(map[channel.Key][]*uuid.UUID)
		for _, batch := range rec.Snapshot() {
			for _, a := range batch.Actions {
				if a.Set == nil || !slices.Equal(a.Set.Path, []string{"calculation"}) {
					continue
				}
				key, ok := a.Set.Value.(*uuid.UUID)
				Expect(ok).To(BeTrue())
				announced[batch.Key] = append(announced[batch.Key], key)
			}
		}
		return announced
	}
	// keyOf returns the channel actions that set the calculation of the output of c to
	// the key of c.
	keyOf := func(c calculation.Calculation) []channel.Action {
		return []channel.Action{channel.NewSetAction(channel.SetPayload{
			Path:  []string{"calculation"},
			Value: &c.Key,
		})}
	}
	retrieve := func(ctx SpecContext, output channel.Key) []calculation.Calculation {
		GinkgoHelper()
		var out []calculation.Calculation
		Expect(svc.NewRetrieve().
			Where(calculation.MatchOutputs(output)).
			Entries(&out).
			Exec(ctx, node.DB)).To(Succeed())
		return out
	}

	Describe("Create", func() {
		It("Should create a calculation on a virtual channel", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, out.Key())).To(ConsistOf(c))
		})

		It(
			"Should store the channels that the expression reads",
			func(ctx SpecContext) {
				a, b := createVirtual(ctx, "a"), createVirtual(ctx, "b")
				out := createVirtual(ctx, "sum")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return b + a + b",
					Reads:      []channel.Key{out.Key()},
				}
				Expect(create(ctx, &c)).To(Succeed())
				want := []channel.Key{a.Key(), b.Key()}
				slices.Sort(want)
				Expect(c.Reads).To(Equal(want))
				Expect(retrieve(ctx, out.Key())[0].Reads).To(Equal(want))
			},
		)

		It("Should fail on an output that stores its samples", func(ctx SpecContext) {
			stored := createChannel(ctx, channel.Channel{
				Name:     "pressure",
				DataType: telem.Float32T,
			})
			c := calculation.Calculation{Output: stored.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channel pressure stores its samples, so no calculation writes it",
				)),
			))
		})

		It("Should fail on an output that another calculation writes", func(
			ctx SpecContext,
		) {
			out := createVirtual(ctx, "doubled")
			first := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &first)).To(Succeed())
			second := calculation.Calculation{Output: out.Key(), Expression: "return 3"}
			Expect(create(ctx, &second)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("another record already writes channel doubled"),
				),
			))
			Expect(retrieve(ctx, out.Key())).To(ConsistOf(first))
		})

		It("Should fail on an output that does not exist", func(ctx SpecContext) {
			c := calculation.Calculation{Output: 1 << 20, Expression: "return 2"}
			Expect(create(ctx, &c)).To(MatchError(query.ErrNotFound))
		})

		It("Should fail on an empty expression", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key()}
			Expect(create(ctx, &c)).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, out.Key())).To(BeEmpty())
		})
	})

	Describe("Apply", func() {
		It("Should send the calculation of the output on its channel stream with the "+
			"dispatch key of an edit that changes its reads", func(ctx SpecContext) {
			createVirtual(ctx, "wide")
			createVirtual(ctx, "narrow")
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return narrow * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channels.Actions().OnChange(rec.Record))
			window := calculation.Window{Duration: new(telem.Second)}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).WithDispatchKey("calculation-api").Apply(
					ctx,
					c.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: "return wide * 4",
					}),
					calculation.NewSetAction(calculation.SetPayload{
						Path: []string{"operations"},
						Value: []calculation.Operation{
							{Variant: calculation.AvgOperation{Window: window}},
						},
					}),
				)
				return err
			})).To(Succeed())
			next := retrieve(ctx, out.Key())[0]
			Expect(next.Expression).To(Equal("return wide * 4"))
			Expect(rec.Snapshot()).To(ConsistOf(SatisfyAll(
				HaveField("Key", out.Key()),
				HaveField("DispatchKey", "calculation-api"),
				HaveField("Actions", Equal(keyOf(next))),
			)))
		})

		It("Should refuse an edit that reads by a bare name a channel that the "+
			"calculation read in a folder, until an edit stops reading it", func(
			ctx SpecContext,
		) {
			top := createVirtual(ctx, "pt")
			plant := MustSucceed(
				groups.CreateOrRetrieve(ctx, "plant", resource.TypeChannel),
			)
			createChannel(ctx, channel.Channel{
				Name:     "pt",
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &plant.Key,
			})
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return plant.pt * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			apply := func(expression string) error {
				return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(
						ctx,
						c.Key,
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{Expression: expression},
						),
					)
					return err
				})
			}
			Expect(apply("return pt * 2")).To(MatchError(SatisfyAll(
				ContainSubstring(`"pt" now reads a channel that is not in a folder, `+
					`but it read a channel in a folder before`),
				Not(ContainSubstring("plant")),
			)))
			Expect(apply("return 2")).To(Succeed())
			Expect(apply("return pt * 2")).To(Succeed())
			Expect(retrieve(ctx, out.Key())).To(ConsistOf(
				HaveField("Reads", ConsistOf(top.Key())),
			))
		})

		expression := func(e string) func(calculation.Calculation) calculation.Action {
			return func(calculation.Calculation) calculation.Action {
				return calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{Expression: e},
				)
			}
		}

		It("Should store the result and return a set of its new reads",
			func(ctx SpecContext) {
				createVirtual(ctx, "first")
				second := createVirtual(ctx, "second")
				out := createVirtual(ctx, "doubled")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return first * 2",
				}
				Expect(create(ctx, &c)).To(Succeed())
				var computed []calculation.Action
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					computed = MustSucceed(svc.NewWriter(tx).Apply(
						ctx,
						c.Key,
						expression("return second * 2")(c),
					))
					return nil
				})).To(Succeed())
				Expect(retrieve(ctx, out.Key())).To(ConsistOf(SatisfyAll(
					HaveField("Expression", "return second * 2"),
					HaveField("Reads", []channel.Key{second.Key()}),
				)))
				Expect(computed).To(Equal([]calculation.Action{
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"reads"},
						Value: []channel.Key{second.Key()},
					}),
				}))
			},
		)

		It("Should compute no action for an edit that keeps the reads", func(
			ctx SpecContext,
		) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(MustSucceed(
					svc.NewWriter(tx).Apply(ctx, c.Key, expression("return 4")(c)),
				)).To(BeEmpty())
				return nil
			})).To(Succeed())
			Expect(retrieve(ctx, out.Key())).
				To(ConsistOf(HaveField("Expression", "return 4")))
		})

		DescribeTable("Should store nothing and return no calculation when it fails",
			func(
				ctx SpecContext,
				act func(calculation.Calculation) calculation.Action,
				matcher OmegaMatcher,
			) {
				out := createVirtual(ctx, "doubled")
				c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					Expect(svc.NewWriter(tx).Apply(ctx, c.Key, act(c))).Error().
						To(matcher)
					return nil
				})).To(Succeed())
				Expect(retrieve(ctx, out.Key())).To(ConsistOf(c))
			},
			Entry("on a create", func(c calculation.Calculation) calculation.Action {
				return calculation.NewCreateAction(
					calculation.CreatePayload{Calculation: c},
				)
			}, MatchError(validate.ErrValidation)),
			Entry(
				"on an empty expression",
				expression(""),
				MatchError(validate.ErrValidation),
			),
			Entry(
				"on an expression that does not compile",
				expression("return missing * 2"),
				MatchError(ContainSubstring("missing")),
			),
			Entry(
				"on a set of the expression path",
				func(calculation.Calculation) calculation.Action {
					return calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"expression"},
						Value: "return 4",
					})
				},
				SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"[expression]: the path names no editable field",
					)),
				),
			),
		)
	})

	Describe("Announcements", func() {
		It(
			"Should announce the calculation of an existing output once, with the "+
				"dispatch key",
			func(ctx SpecContext) {
				createVirtual(ctx, "wide")
				output := createVirtual(ctx, "doubled")
				rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
				DeferCleanup(channels.Actions().OnChange(rec.Record))
				c := calculation.Calculation{
					Output:     output.Key(),
					Expression: "return wide * 2",
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).WithDispatchKey("dk").Create(ctx, &c)
				})).To(Succeed())
				Expect(announcedOf(rec)[output.Key()]).
					To(Equal([]*uuid.UUID{&c.Key}))
				Expect(rec.Snapshot()).To(ContainElement(SatisfyAll(
					HaveField("Key", output.Key()),
					HaveField("DispatchKey", "dk"),
				)))
			},
		)

		It("Should announce that a deleted calculation writes its output no more", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "wide")
			output := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     output.Key(),
				Expression: "return wide * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channels.Actions().OnChange(rec.Record))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
			Expect(announcedOf(rec)).To(Equal(map[channel.Key][]*uuid.UUID{
				output.Key(): {nil},
			}))
		})

		// none returns no operations.
		none := func(channel.Key) []calculation.Operation { return nil }
		// windowed returns one max window that reset resets.
		windowed := func(reset channel.Key) []calculation.Operation {
			return []calculation.Operation{{Variant: calculation.MaxOperation{
				Window: calculation.Window{Reset: &reset},
			}}}
		}
		// setExpression returns a set of the expression to expression.
		setExpression := func(expression string) func(channel.Key) calculation.Action {
			return func(channel.Key) calculation.Action {
				return calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{Expression: expression},
				)
			}
		}
		// setOperations returns a set of the operations to those that ops returns.
		setOperations := func(
			ops func(reset channel.Key) []calculation.Operation,
		) func(channel.Key) calculation.Action {
			return func(reset channel.Key) calculation.Action {
				return calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"operations"},
					Value: ops(reset),
				})
			}
		}
		// edit creates a calculation of wide that writes doubled with the operations
		// that ops returns for a reset channel, beside a channel named narrow. It
		// records the channel actions of the action that act returns for the reset
		// channel, and returns them with the stored calculation.
		edit := func(
			ctx SpecContext,
			ops func(reset channel.Key) []calculation.Operation,
			act func(reset channel.Key) calculation.Action,
		) ([]actions.Scoped[channel.Key, channel.Action], calculation.Calculation) {
			GinkgoHelper()
			createVirtual(ctx, "wide")
			createVirtual(ctx, "narrow")
			reset := createChannel(ctx, channel.Channel{
				Name:     "reset",
				DataType: telem.BooleanT,
				Virtual:  true,
			})
			output := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     output.Key(),
				Expression: "return wide * 2",
				Operations: ops(reset.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channels.Actions().OnChange(rec.Record))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, c.Key, act(reset.Key()))
				return err
			})).To(Succeed())
			return rec.Snapshot(), retrieve(ctx, output.Key())[0]
		}

		DescribeTable("Should announce the calculation again for an edit that changes "+
			"the channels it links",
			func(ctx SpecContext, act func(channel.Key) calculation.Action) {
				batches, next := edit(ctx, none, act)
				Expect(batches).To(ConsistOf(SatisfyAll(
					HaveField("Key", next.Output),
					HaveField("Actions", Equal(keyOf(next))),
				)))
			},
			Entry("of the expression", setExpression("return narrow * 2")),
			Entry("of the operations alone", setOperations(windowed)),
		)

		DescribeTable("Should announce nothing for an edit that keeps the channels "+
			"it links",
			func(
				ctx SpecContext,
				ops func(channel.Key) []calculation.Operation,
				act func(channel.Key) calculation.Action,
			) {
				batches, _ := edit(ctx, ops, act)
				Expect(batches).To(BeEmpty())
			},
			Entry(
				"of the expression of a calculation with no operations",
				none,
				setExpression("return wide * 2"),
			),
			Entry(
				"of a window that a channel resets, built again",
				windowed,
				setOperations(windowed),
			),
			Entry(
				"of the expression, to one that reads the same channels",
				none,
				setExpression("return wide * 3"),
			),
			Entry("of the operations, to a window that no channel resets", none,
				setOperations(func(channel.Key) []calculation.Operation {
					return []calculation.Operation{{Variant: calculation.AvgOperation{
						Window: calculation.Window{Duration: new(telem.Second)},
					}}}
				}),
			),
		)

		It("Should announce nothing for a channel that no calculation writes", func(
			ctx SpecContext,
		) {
			rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channels.Actions().OnChange(rec.Record))
			plain := createVirtual(ctx, "plain")
			Expect(createdOf(rec)[plain.Key()]).To(Equal(plain))
			Expect(announcedOf(rec)).To(BeEmpty())
		})
	})

	Describe("CreateOutput", func() {
		createOutput := func(ctx SpecContext, c *calculation.Calculation, name string) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).
					CreateOutput(ctx, c, channel.Channel{Name: name})
				return err
			})
		}

		It(
			"Should make a virtual output typed by the expression, with no index",
			func(
				ctx SpecContext,
			) {
				createChannel(ctx, channel.Channel{
					Name:     "wide",
					DataType: telem.Int64T,
					Virtual:  true,
				})
				c := calculation.Calculation{Expression: "return wide * 2"}
				Expect(createOutput(ctx, &c, "doubled")).To(Succeed())
				Expect(retrieve(ctx, c.Output)).To(ConsistOf(c))
				var output channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(c.Output)).
					Entry(&output).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(output.Name).To(Equal("doubled"))
				Expect(output.Virtual).To(BeTrue())
				Expect(output.DataType).To(Equal(telem.Int64T))
				Expect(channels.NewRetrieve().
					Where(channel.MatchNames("doubled_time")).
					Exists(ctx, node.DB)).To(BeFalse())
			},
		)

		It("Should keep the description of the output and set its other fields", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "wide")
			c := calculation.Calculation{Expression: "return wide * 2"}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).CreateOutput(ctx, &c, channel.Channel{
					Name:        "doubled",
					Description: "twice the width",
					DataType:    telem.StringT,
				})
				return err
			})).To(Succeed())
			var output channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&output).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(output.Name).To(Equal("doubled"))
			Expect(output.Description).To(Equal("twice the width"))
			Expect(output.DataType).To(Equal(telem.Float32T))
			Expect(output.Virtual).To(BeTrue())
		})

		It(
			"Should create the output alone, and announce the calculation for the "+
				"output",
			func(
				ctx SpecContext,
			) {
				createVirtual(ctx, "wide")
				rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
				DeferCleanup(channels.Actions().OnChange(rec.Record))
				window := calculation.Window{Duration: new(telem.Second)}
				c := calculation.Calculation{
					Expression: "return wide * 2",
					Operations: []calculation.Operation{
						{Variant: calculation.AvgOperation{Window: window}},
					},
				}
				Expect(createOutput(ctx, &c, "doubled")).To(Succeed())
				created := createdOf(rec)
				Expect(created).To(HaveLen(1))
				Expect(announcedOf(rec)).To(Equal(map[channel.Key][]*uuid.UUID{
					c.Output: {&c.Key},
				}))
			},
		)

		It("Should fail an operation of no type before it makes an output", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "wide")
			c := calculation.Calculation{
				Expression: "return wide * 2",
				Operations: []calculation.Operation{{}},
			}
			Expect(
				createOutput(ctx, &c, "doubled"),
			).To(MatchError(validate.ErrValidation))
			Expect(channels.NewRetrieve().
				Where(channel.MatchNames("doubled")).
				Exists(ctx, node.DB)).To(BeFalse())
		})

		It("Should fail on a calculation that names its output", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(
				createOutput(ctx, &c, "other"),
			).To(MatchError(validate.ErrValidation))
		})

		It("Should return no channels when the calculation fails to create", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "wide")
			first := calculation.Calculation{Expression: "return wide * 2"}
			Expect(createOutput(ctx, &first, "doubled")).To(Succeed())
			c := calculation.Calculation{Key: first.Key, Expression: "return wide * 3"}
			tx := DeferClose(node.DB.OpenTx())
			Expect(svc.NewWriter(tx).CreateOutput(
				ctx,
				&c,
				channel.Channel{Name: "tripled"},
			)).Error().To(MatchError(ContainSubstring("already exists")))
		})

		It("Should keep the diagnostics of a made output that does not compile", func(
			ctx SpecContext,
		) {
			c := calculation.Calculation{Expression: "return missing * 2"}
			expectDiagnostics(createOutput(ctx, &c, "doubled"))
		})

		It("Should make no output for an expression that does not compile", func(
			ctx SpecContext,
		) {
			c := calculation.Calculation{Expression: "return missing * 2"}
			Expect(
				createOutput(ctx, &c, "doubled"),
			).To(MatchError(ContainSubstring("missing")))
			Expect(channels.NewRetrieve().
				Where(channel.MatchNames("doubled")).
				Exists(ctx, node.DB)).To(BeFalse())
		})
	})

	Describe("Units", func() {
		const ignored = channel.UnitKey(telem.UnknownUnit)
		var in channel.Channel
		BeforeEach(func(ctx SpecContext) {
			in = createVirtual(ctx, "in")
			createVirtual(ctx, "other")
		})
		// label gives ch the unit text, and tells svc as the Core does.
		label := func(
			ctx SpecContext,
			ch channel.Channel,
			old, text string,
			keep func(gorp.Target) bool,
		) {
			GinkgoHelper()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := channels.NewWriter(tx).Apply(ctx, ch.Key(),
					channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: text}),
				); err != nil {
					return err
				}
				return svc.AdoptUnits(ctx, tx, map[channel.Key]channel.UnitLabel{
					ch.Key(): {Old: old, New: text},
				}, keep)
			})).To(Succeed())
		}
		// output creates a calculation of expression with a new output named name.
		output := func(
			ctx SpecContext, name, expression string,
		) (c calculation.Calculation, err error) {
			c.Expression = expression
			err = node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).
					CreateOutput(ctx, &c, channel.Channel{Name: name})
				return err
			})
			if err != nil {
				return calculation.Calculation{}, err
			}
			return c, nil
		}
		stored := func(ctx SpecContext, key calculation.Key) calculation.Calculation {
			GinkgoHelper()
			var c calculation.Calculation
			Expect(svc.NewRetrieve().
				Where(calculation.MatchKeys(key)).
				Entry(&c).
				Exec(ctx, node.DB)).To(Succeed())
			return c
		}
		edit := func(ctx SpecContext, key calculation.Key, expression string) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, key,
					calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{Expression: expression},
					))
				return err
			})
		}

		// move gives ch the unit text, and tells svc as the Core does.
		move := func(ctx SpecContext, ch channel.Key, old, text string) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if _, err := channels.NewWriter(tx).Apply(ctx, ch,
					channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text}),
				); err != nil {
					return err
				}
				return svc.KeepUnits(ctx, tx, ch, channel.UnitMove{
					Old: old, New: text,
				}, nil)
			})
		}

		Describe("KeepUnits", func() {
			// outputInPSI creates a calculation that gives in to a new channel in psi.
			outputInPSI := func(ctx SpecContext, name string) calculation.Calculation {
				GinkgoHelper()
				label(ctx, in, "", "psi", nil)
				c := MustSucceed(output(ctx, name, "return in"))
				Expect(move(ctx, c.Output, "", "psi")).To(Succeed())
				return stored(ctx, c.Key)
			}

			It("Should keep the unit of a channel that a calculation reads", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				c := MustSucceed(output(ctx, "kept", "return in + 50psi"))
				Expect(move(ctx, in.Key(), "psi", "V")).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(ConsistOf(
					channel.UnitUse{Channel: in.Key(), Unit: 0},
				))
				By("Editing another number of the expression")
				Expect(edit(ctx, c.Key, "return in + 60psi")).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(ConsistOf(
					channel.UnitUse{Channel: in.Key(), Unit: 0},
				))
			})

			It("Should follow the unit of a channel once a person asks", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				c := MustSucceed(output(ctx, "follows", "return in + 50bar"))
				Expect(move(ctx, in.Key(), "psi", "bar")).To(Succeed())
				Expect(edit(ctx, c.Key, "return in + 50V")).
					To(MatchError(ContainSubstring("incompatible dimensions")))
				follow := calculation.NewFollowUnitAction(
					calculation.FollowUnitPayload{Channel: in.Key()},
				)
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					added, err := svc.NewWriter(tx).Apply(ctx, c.Key, follow)
					Expect(added).To(ConsistOf(HaveField("Set", HaveValue(
						HaveField("Path", Equal([]string{"units"})),
					))))
					return err
				})).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			})

			It("Should leave a calculation that keep accepts", func(ctx SpecContext) {
				label(ctx, in, "", "psi", nil)
				c := MustSucceed(output(ctx, "left", "return in"))
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.KeepUnits(ctx, tx, in.Key(), channel.UnitMove{
						Old: "psi", New: "bar",
					}, func(holder gorp.Target) bool {
						return holder ==
							gorp.NewTarget(string(resource.TypeCalculation), c.Key)
					})
				})).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			})

			It("Should keep the unit that a calculation gives its results in", func(
				ctx SpecContext,
			) {
				c := outputInPSI(ctx, "gives")
				Expect(move(ctx, c.Output, "psi", "bar")).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(ConsistOf(
					channel.UnitUse{Channel: c.Output, Unit: 0},
				))
			})

			DescribeTable("Should refuse a unit that the results do not convert to",
				func(ctx SpecContext, unit string) {
					c := outputInPSI(ctx, "refuses")
					refusal := SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							`the calculation of channel "refuses" gives its results in `+
								"psi, which does not convert to "+unit,
						)),
						WithTransform(func(err error) []string {
							return MustBeOK(errors.AsType[validate.PathError](err)).Path
						}, Equal([]string{"unit"})),
					)
					Expect(move(ctx, c.Output, "psi", unit)).To(refusal)
					By("Moving a calculation that already names its unit")
					Expect(move(ctx, c.Output, "psi", "bar")).To(Succeed())
					Expect(move(ctx, c.Output, "bar", unit)).To(refusal)
					By("Taking the unit away")
					Expect(move(ctx, c.Output, "bar", "")).To(Succeed())
				},
				Entry("of another quantity", "V"),
				Entry("that only a person knows", "widgets"),
				Entry("with another zero", "psig"),
			)

			It("Should refuse a unit that gives whole numbers a fraction", func(
				ctx SpecContext,
			) {
				refusal := func(path string) types.GomegaMatcher {
					return SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							`the calculation of channel "counts" gives whole numbers in `+
								"psi, and in bar they have a fraction",
						)),
						WithTransform(func(err error) []string {
							return MustBeOK(errors.AsType[validate.PathError](err)).Path
						}, Equal([]string{path})),
					)
				}
				createChannel(ctx, channel.Channel{
					Name: "whole", DataType: telem.Int16T, Virtual: true,
				})
				c := MustSucceed(output(ctx, "counts", "return whole + whole"))
				Expect(move(ctx, c.Output, "", "psi")).To(Succeed())
				Expect(move(ctx, c.Output, "psi", "bar")).To(refusal("unit"))
				By("Giving decimals")
				Expect(edit(ctx, c.Key, "return f64(whole + whole)")).To(Succeed())
				Expect(move(ctx, c.Output, "psi", "bar")).To(Succeed())
				By("Giving whole numbers again")
				Expect(edit(ctx, c.Key, "return whole + whole")).
					To(refusal("expression"))
				By("Taking the unit away")
				Expect(move(ctx, c.Output, "bar", "")).To(Succeed())
				Expect(edit(ctx, c.Key, "return whole + whole")).To(Succeed())
			})
		})

		// affected returns the calculations that the change of a stored channel to next
		// affects, and the number of them that allowed hides.
		affected := func(
			ctx SpecContext, allowed bool, next channel.Channel,
		) ([]channel.AffectedProgram, int) {
			GinkgoHelper()
			var prev channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(next.Key())).
				Entry(&prev).
				Exec(ctx, node.DB)).To(Succeed())
			changes := channel.Changes{{Prev: prev, Next: next}}
			return MustSucceed2(svc.AffectedBy(
				ctx,
				node.DB,
				MustSucceed(svc.Retype(ctx, node.DB, changes)),
				func(resource.ID) bool { return allowed },
			))
		}

		Describe("AffectedBy with a corrected unit", func() {
			// changes returns what changes once the unit of ch has the label text.
			changes := func(
				ctx SpecContext, ch channel.Key, text string,
			) []channel.AffectedProgram {
				GinkgoHelper()
				var stored channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(ch)).
					Entry(&stored).
					Exec(ctx, node.DB)).To(Succeed())
				effects, hidden := affected(
					ctx,
					true,
					MustSucceed(channel.LabelUnit(stored, stored.Unit, text)),
				)
				Expect(hidden).To(BeZero())
				return effects
			}
			effect := func(name string, matcher types.GomegaMatcher) types.GomegaMatcher {
				return ConsistOf(SatisfyAll(
					HaveField("Name", name),
					HaveField("Changes", ConsistOf(matcher)),
				))
			}
			otherNumbers := Equal(channel.ProgramChange{
				Message: "the calculation gives other numbers",
			})

			It("Should name a calculation that gives other numbers", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				c := MustSucceed(output(ctx, "converts", "return in + 50psi"))
				MustSucceed(output(ctx, "plain", "return in * 2.0"))
				effects := changes(ctx, in.Key(), "bar")
				Expect(effects).To(effect("converts", otherNumbers))
				Expect(effects[0].Record).To(Equal(channel.ResourceID(c.Output)))
			})

			It("Should name a calculation that kept a unit of the channel", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				MustSucceed(output(ctx, "kept", "return in + 50"))
				Expect(move(ctx, in.Key(), "psi", "bar")).To(Succeed())
				Expect(changes(ctx, in.Key(), "kPa")).To(effect("kept", Equal(
					channel.ProgramChange{
						Message: "converts each new sample from kPa to psi",
					},
				)))
			})

			It("Should name a calculation that skips samples of an unknown unit", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				MustSucceed(output(ctx, "plain", "return in + 50"))
				unknown := in
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(in.Key())).
					Entry(&unknown).
					Exec(ctx, node.DB)).To(Succeed())
				unknown = MustSucceed(channel.SetUnitPayload{}.Handle(unknown))
				Expect(gorp.WrapWriter[channel.Key, *channel.Channel](node.DB).
					Set(ctx, &unknown)).To(Succeed())
				Expect(changes(ctx, in.Key(), "V")).To(effect("plain", Equal(
					channel.ProgramChange{
						Message: "skips each new sample, since V does not convert to psi",
					},
				)))
			})

			It("Should name a calculation that does not compile with the label", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				MustSucceed(output(ctx, "refused", "return in + 50psi"))
				Expect(changes(ctx, in.Key(), "K")).To(effect("refused", SatisfyAll(
					HaveField("Refused", BeTrue()),
					HaveField("Message", ContainSubstring("incompatible dimensions")),
				)))
			})

			It("Should name the calculation that writes the channel", func(
				ctx SpecContext,
			) {
				label(ctx, in, "", "psi", nil)
				c := MustSucceed(output(ctx, "written", "return in"))
				var out channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(c.Output)).
					Entry(&out).
					Exec(ctx, node.DB)).To(Succeed())
				By("Giving the output its first unit")
				Expect(changes(ctx, c.Output, "bar")).To(BeEmpty())
				label(ctx, out, "", "psi", nil)
				By("Correcting the unit")
				Expect(
					changes(ctx, c.Output, "bar"),
				).To(effect("written", otherNumbers))
			})

			It("Should leave out a calculation that ignores the unit", func(
				ctx SpecContext,
			) {
				MustSucceed(output(ctx, "ignores", "return in + 50psi"))
				By("Giving the channel its first unit")
				Expect(changes(ctx, in.Key(), "bar")).To(BeEmpty())
				label(ctx, in, "", "bar", nil)
				By("Correcting the unit")
				Expect(changes(ctx, in.Key(), "kPa")).To(BeEmpty())
			})
		})

		Describe("Another data type", func() {
			decimals := func(ch channel.Channel) channel.Channel {
				ch.DataType = telem.Float64T
				return ch
			}
			var whole channel.Channel
			BeforeEach(func(ctx SpecContext) {
				whole = createChannel(ctx, channel.Channel{
					Name: "whole", DataType: telem.Int16T, Virtual: true,
				})
			})

			It("Should give each calculation after the channel its new type", func(
				ctx SpecContext,
			) {
				once := MustSucceed(output(ctx, "once", "return whole * 2"))
				twice := MustSucceed(output(ctx, "twice", "return once * 2"))
				MustSucceed(output(ctx, "hot", "return twice > 5"))
				changes := MustSucceed(svc.Retype(ctx, node.DB, channel.Changes{
					{Prev: whole, Next: decimals(whole)},
				}))
				Expect(changes.Keys()).
					To(Equal([]channel.Key{whole.Key(), once.Output, twice.Output}))
				for _, c := range changes {
					Expect(c.Prev.DataType).To(Equal(telem.Int16T))
					Expect(c.Next.DataType).To(Equal(telem.Float64T))
				}
				Expect(affected(ctx, true, decimals(whole))).To(BeEmpty())
			})

			It("Should name a calculation that does not compile with it", func(
				ctx SpecContext,
			) {
				once := MustSucceed(output(ctx, "once", "return whole * 2"))
				MustSucceed(output(
					ctx, "typed", "x i16 := once\nreturn x",
				))
				effects, _ := affected(ctx, true, decimals(whole))
				Expect(effects).To(ConsistOf(SatisfyAll(
					HaveField("Name", "typed"),
					HaveField("Changes", ConsistOf(HaveField("Refused", BeTrue()))),
				)))
				Expect(stored(ctx, once.Key).Units).To(BeEmpty())
			})
		})

		Describe("AffectedBy with another unit", func() {
			var whole channel.Channel
			BeforeEach(func(ctx SpecContext) {
				whole = createChannel(ctx, channel.Channel{
					Name:     "whole",
					DataType: telem.Int16T,
					Virtual:  true,
					Units:    map[channel.UnitKey]string{0: "psi"},
				})
			})
			// to returns ch with new samples in the unit that text names.
			to := func(ch channel.Channel, text string) channel.Channel {
				GinkgoHelper()
				return MustSucceed(channel.SetUnitPayload{Unit: text}.Handle(ch))
			}
			// changes returns the changes of each calculation once the new samples of
			// whole are in the unit that text names.
			changes := func(
				ctx SpecContext, text string, allowed bool,
			) (map[string][]channel.ProgramChange, int) {
				GinkgoHelper()
				effects, hidden := affected(ctx, allowed, to(whole, text))
				byName := make(map[string][]channel.ProgramChange, len(effects))
				for _, e := range effects {
					byName[e.Name] = e.Changes
				}
				return byName, hidden
			}

			It("Should name a calculation that skips the samples", func(
				ctx SpecContext,
			) {
				c := MustSucceed(output(ctx, "skips", "return whole + whole"))
				byName, _ := changes(ctx, "V", true)
				Expect(byName).To(Equal(map[string][]channel.ProgramChange{"skips": {
					{Message: "skips each new sample, since V does not convert to psi"},
				}}))
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			})

			It("Should name a calculation that keeps another unit than the first one",
				func(ctx SpecContext) {
					back := createChannel(ctx, channel.Channel{
						Name:     "back",
						DataType: telem.Float32T,
						Virtual:  true,
						Unit:     2,
						Units:    map[channel.UnitKey]string{0: "psi", 1: "V", 2: ""},
					})
					MustSucceed(output(ctx, "kept", "return back"))
					Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.KeepUnits(ctx, tx, back.Key(), channel.UnitMove{
							Key: 1, Old: "V",
						}, nil)
					})).To(Succeed())
					effects, _ := affected(ctx, true, to(back, "psi"))
					Expect(effects).To(ConsistOf(HaveField("Changes", ConsistOf(
						channel.ProgramChange{
							Message: "skips each new sample, since psi " +
								"does not convert to V",
						},
					))))
				})

			It("Should name the calculation that refuses the change", func(
				ctx SpecContext,
			) {
				c := MustSucceed(output(ctx, "written", "return whole + whole"))
				retrieve := channels.NewRetrieve().Where(channel.MatchKeys(c.Output))
				var out channel.Channel
				Expect(retrieve.Entry(&out).Exec(ctx, node.DB)).To(Succeed())
				label(ctx, out, "", "psi", nil)
				Expect(retrieve.Entry(&out).Exec(ctx, node.DB)).To(Succeed())
				Expect(out.UnitText()).To(Equal("psi"))
				changesTo := func(text string) []channel.ProgramChange {
					GinkgoHelper()
					effects, _ := affected(ctx, true, to(out, text))
					return lo.FlatMap(effects, func(
						e channel.AffectedProgram, _ int,
					) []channel.ProgramChange {
						return e.Changes
					})
				}
				Expect(changesTo("V")).To(ConsistOf(channel.ProgramChange{
					Message: `the calculation of channel "written" gives its results in ` +
						"psi, which does not convert to V. Change the calculation, or " +
						"correct the unit",
					Blocking: true,
				}))
				Expect(changesTo("bar")).To(ConsistOf(SatisfyAll(
					HaveField("Message", ContainSubstring(
						"gives whole numbers in psi, and in bar they have a fraction",
					)),
					HaveField("Blocking", BeTrue()),
				)))
				By("Only stopping the calculation after a correction")
				effects, _ := affected(ctx, true, MustSucceed(
					channel.LabelUnitPayload{Key: out.Unit, Unit: "V"}.Handle(out),
				))
				Expect(effects).To(ConsistOf(HaveField("Changes", ConsistOf(SatisfyAll(
					HaveField("Refused", BeTrue()),
					HaveField("Blocking", BeFalse()),
				)))))
				By("Leaving out a calculation whose results convert")
				Expect(edit(ctx, c.Key, "return f64(whole + whole)")).To(Succeed())
				Expect(retrieve.Entry(&out).Exec(ctx, node.DB)).To(Succeed())
				Expect(changesTo("bar")).To(BeEmpty())
			})

			It("Should not refuse the correction of a unit", func(ctx SpecContext) {
				c := MustSucceed(output(ctx, "corrected", "return f64(whole + whole)"))
				retrieve := channels.NewRetrieve().Where(channel.MatchKeys(c.Output))
				var out channel.Channel
				Expect(retrieve.Entry(&out).Exec(ctx, node.DB)).To(Succeed())
				label(ctx, out, "", "psi", nil)
				Expect(move(ctx, c.Output, "psi", "bar")).To(Succeed())
				Expect(retrieve.Entry(&out).Exec(ctx, node.DB)).To(Succeed())
				Expect(out.UnitText()).To(Equal("bar"))
				next := MustSucceed(channel.LabelUnitPayload{
					Key: out.Unit, Unit: "V",
				}.Handle(out))
				effects, _ := affected(ctx, true, next)
				Expect(effects).To(ConsistOf(HaveField("Changes", ConsistOf(
					channel.ProgramChange{
						Message: "writes each sample in psi, which does not convert to V",
					},
				))))
			})

			It("Should name a calculation that takes only whole numbers", func(
				ctx SpecContext,
			) {
				MustSucceed(output(ctx, "decimals", "return whole * whole"))
				MustSucceed(output(ctx, "refused", "return whole % i16(2)"))
				byName, hidden := changes(ctx, "bar", true)
				Expect(byName).To(HaveLen(1))
				Expect(byName["refused"]).
					To(ConsistOf(HaveField("Refused", BeTrue())))
				Expect(hidden).To(BeZero())
				By("Counting it for a person who cannot open it")
				byName, hidden = changes(ctx, "bar", false)
				Expect(byName).To(BeEmpty())
				Expect(hidden).To(Equal(1))
			})

			It("Should return nothing for the unit that the channel has", func(
				ctx SpecContext,
			) {
				MustSucceed(output(ctx, "same", "return whole % i16(2)"))
				byName, hidden := changes(ctx, "psi", true)
				Expect(byName).To(BeEmpty())
				Expect(hidden).To(BeZero())
			})
		})

		It("Should read a channel in its unit", func(ctx SpecContext) {
			label(ctx, in, "", "K", nil)
			MustSucceed(output(ctx, "fits", "return in + 5K"))
			Expect(output(ctx, "refused", "return in + 50psi")).Error().
				To(MatchError(ContainSubstring("incompatible dimensions")))
		})

		It("Should read an output in the unit of its channel", func(ctx SpecContext) {
			label(ctx, in, "", "K", nil)
			c := MustSucceed(output(ctx, "out", "return in * 2.0"))
			MustSucceed(output(ctx, "before", "return out + 50psi"))
			var out channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&out).
				Exec(ctx, node.DB)).To(Succeed())
			label(ctx, out, "", "bar", nil)
			MustSucceed(output(ctx, "after", "return out + 50psi"))
			Expect(output(ctx, "refused", "return out + 5K")).Error().
				To(MatchError(ContainSubstring("incompatible dimensions")))
		})

		It(
			"Should refuse at the expression a result that does not convert to the unit "+
				"of the output",
			func(ctx SpecContext) {
				label(ctx, in, "", "K", nil)
				out := createVirtual(ctx, "out")
				label(ctx, out, "", "bar", nil)
				err := create(ctx, &calculation.Calculation{
					Output: out.Key(), Expression: "return in * 2.0",
				})
				Expect(err).To(MatchError(ContainSubstring("cannot write K to")))
				Expect(MustBeOK(errors.AsType[validate.PathError](err)).Path).
					To(Equal([]string{"expression"}))
			},
		)

		DescribeTable(
			"Should check the unit of a derivative against the output",
			func(
				ctx SpecContext, input, unit string, want types.GomegaMatcher,
			) {
				from := createVirtual(ctx, input)
				label(ctx, from, "", "psi", nil)
				out := createChannel(ctx, channel.Channel{
					Name: "out", DataType: telem.Float64T, Virtual: true,
				})
				label(ctx, out, "", unit, nil)
				Expect(create(ctx, &calculation.Calculation{
					Output:     out.Key(),
					Expression: "return " + input,
					Operations: []calculation.Operation{
						{Variant: calculation.DerivativeOperation{}},
					},
				})).To(want)
			},
			Entry("that converts", "tank", "psi/min", Succeed()),
			Entry(
				"that converts, of a channel named rate",
				"rate",
				"psi/min",
				Succeed(),
			),
			Entry("that does not convert", "tank", "psi", MatchError(
				ContainSubstring("cannot write psi/s to the result of 'rate' (psi)"),
			)),
		)

		cannotWrite := func(unit string) types.GomegaMatcher {
			return MatchError(ContainSubstring(
				"cannot write " + unit + " to the result of 'calculation' (widgets)",
			))
		}
		DescribeTable("Should write an output in the text of a person",
			func(ctx SpecContext, expression string, want types.GomegaMatcher) {
				label(ctx, createVirtual(ctx, "tank"), "", "psi", nil)
				label(ctx, createVirtual(ctx, "parts"), "", "widgets", nil)
				out := createVirtual(ctx, "out")
				label(ctx, out, "", "widgets", nil)
				Expect(create(ctx, &calculation.Calculation{
					Output: out.Key(), Expression: expression,
				})).To(want)
			},
			Entry("from the same text", "return parts * 2", Succeed()),
			Entry("from a number with no unit", "return other", Succeed()),
			Entry("from a cast to no unit", "return f32(tank)", Succeed()),
			Entry("but not from psi", "return tank", cannotWrite("psi")),
			Entry("but not from a product of the text",
				"return parts * tank", cannotWrite("widgets·psi")),
		)

		It("Should keep the results of an output that gets the text of a person", func(
			ctx SpecContext,
		) {
			label(ctx, createVirtual(ctx, "tank"), "", "psi", nil)
			c := MustSucceed(output(ctx, "out", "return tank"))
			var out channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&out).
				Exec(ctx, node.DB)).To(Succeed())
			label(ctx, out, "", "widgets", nil)
			Expect(stored(ctx, c.Key).Units).
				To(ConsistOf(channel.UnitUse{Channel: c.Output, Unit: ignored}))
		})

		It("Should ignore the first unit of a channel that it read before", func(
			ctx SpecContext,
		) {
			c := MustSucceed(output(ctx, "calc", "return in + other + 50psi"))
			rec := &acttestutil.Recorder[calculation.Key, calculation.Action]{}
			DeferCleanup(svc.Actions().OnChange(rec.Record))
			label(ctx, in, "", "K", nil)
			Expect(stored(ctx, c.Key).Units).
				To(ConsistOf(channel.UnitUse{Channel: in.Key(), Unit: ignored}))
			Eventually(rec.Snapshot).Should(ContainElement(HaveField("Actions",
				ConsistOf(HaveField("Set", HaveValue(Equal(calculation.SetPayload{
					Path:  []string{"units"},
					Value: []channel.UnitUse{{Channel: in.Key(), Unit: ignored}},
				})))),
			)))
			By("Compiling the expression again")
			Expect(edit(ctx, c.Key, "return in + other + 60psi")).To(Succeed())
			Expect(stored(ctx, c.Key).Units).To(HaveLen(1))
			By("Dropping the channel from the expression, then reading it again")
			Expect(edit(ctx, c.Key, "return other + 60psi")).To(Succeed())
			Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			Expect(edit(ctx, c.Key, "return in + 60psi")).
				To(MatchError(ContainSubstring("incompatible dimensions")))
		})

		DescribeTable("Should follow the first unit of a channel that it read before",
			func(ctx SpecContext, expression string) {
				label(ctx, createVirtual(ctx, "tank"), "", "psi", nil)
				c := MustSucceed(output(ctx, "calc", expression))
				label(ctx, in, "", "bar", nil)
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
				Expect(output(ctx, "refused", "return in + 5K")).Error().
					To(MatchError(ContainSubstring("incompatible dimensions")))
			},
			Entry("in a number with no unit", "return in * 2.0"),
			Entry("in a comparison with a number with no unit",
				"if in > 50 { return 1.0 } return 0.0"),
			Entry("in a sum with a channel with no unit", "return in + other"),
		)

		DescribeTable("Should ignore the first unit of a channel that changes a number",
			func(ctx SpecContext, expression string) {
				label(ctx, createVirtual(ctx, "tank"), "", "psi", nil)
				c := MustSucceed(output(ctx, "calc", expression))
				label(ctx, in, "", "bar", nil)
				Expect(stored(ctx, c.Key).Units).
					To(ConsistOf(channel.UnitUse{Channel: in.Key(), Unit: ignored}))
				By("Taking the number that the unit changes out of the expression")
				Expect(edit(ctx, c.Key, "return in * 3.0")).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			},
			Entry("in a comparison", "if in > 50psi { return 1.0 } return 0.0"),
			Entry("in a sum with a number", "return in + 50psi"),
			Entry("in a sum with a channel", "return in + tank"),
		)

		It("Should ignore a first unit that converts into the unit of the output", func(
			ctx SpecContext,
		) {
			c := MustSucceed(output(ctx, "out", "return in * 2.0"))
			var out channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&out).
				Exec(ctx, node.DB)).To(Succeed())
			label(ctx, out, "", "psi", nil)
			label(ctx, in, "", "bar", nil)
			Expect(stored(ctx, c.Key).Units).
				To(ConsistOf(channel.UnitUse{Channel: in.Key(), Unit: ignored}))
		})

		It("Should ignore each first unit while one of them changes a number", func(
			ctx SpecContext,
		) {
			other := createVirtual(ctx, "second")
			c := MustSucceed(output(ctx, "calc", "return in + 50psi + second * 2.0"))
			label(ctx, in, "", "bar", nil)
			label(ctx, other, "", "psi", nil)
			Expect(stored(ctx, c.Key).Units).To(ConsistOf(
				channel.UnitUse{Channel: in.Key(), Unit: ignored},
				channel.UnitUse{Channel: other.Key(), Unit: ignored},
			))
		})

		It("Should keep a channel in its first unit when another one gets a unit", func(
			ctx SpecContext,
		) {
			second := createVirtual(ctx, "second")
			c := MustSucceed(output(
				ctx, "calc", "return in * 2.0 + second * 3.0 + 50psi",
			))
			label(ctx, in, "", "bar", nil)
			Expect(move(ctx, in.Key(), "bar", "psi")).To(Succeed())
			label(ctx, second, "", "psi", nil)
			Expect(stored(ctx, c.Key).Units).To(ConsistOf(
				channel.UnitUse{Channel: in.Key(), Unit: ignored},
				channel.UnitUse{Channel: second.Key(), Unit: ignored},
			))
		})

		It("Should keep a channel in its first unit when another number changes", func(
			ctx SpecContext,
		) {
			c := MustSucceed(output(ctx, "calc", "return in + 50psi"))
			label(ctx, in, "", "bar", nil)
			Expect(move(ctx, in.Key(), "bar", "psi")).To(Succeed())
			Expect(edit(ctx, c.Key, "return in + 60")).To(Succeed())
			Expect(stored(ctx, c.Key).Units).
				To(ConsistOf(channel.UnitUse{Channel: in.Key(), Unit: ignored}))
		})

		It("Should keep the results of a calculation whose output gets its first unit",
			func(ctx SpecContext) {
				label(ctx, in, "", "K", nil)
				c := MustSucceed(output(ctx, "calc", "return in * 2.0"))
				var out channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(c.Output)).
					Entry(&out).
					Exec(ctx, node.DB)).To(Succeed())
				kept := channel.UnitUse{Channel: out.Key(), Unit: ignored}
				label(ctx, out, "", "bar", nil)
				Expect(stored(ctx, c.Key).Units).To(ConsistOf(kept))
				By("Compiling the expression again")
				Expect(edit(ctx, c.Key, "return in * 3.0")).To(Succeed())
				Expect(stored(ctx, c.Key).Units).To(ConsistOf(kept))
			})

		It("Should convert to the unit of an output whose first label was corrected",
			func(ctx SpecContext) {
				label(ctx, in, "", "K", nil)
				c := MustSucceed(output(ctx, "calc", "return in * 2.0"))
				var out channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(c.Output)).
					Entry(&out).
					Exec(ctx, node.DB)).To(Succeed())
				label(ctx, out, "", "°R", nil)
				Expect(stored(ctx, c.Key).Units).ToNot(BeEmpty())
				By("Naming the unit that the results are in")
				label(ctx, out, "°R", "K", nil)
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
				By("Asking for another unit")
				label(ctx, out, "K", "°R", nil)
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			})

		DescribeTable("Should change no calculation",
			func(ctx SpecContext, old, text string, keep func(gorp.Target) bool) {
				c := MustSucceed(output(ctx, "calc", "return in + 50psi"))
				label(ctx, in, old, text, keep)
				Expect(stored(ctx, c.Key).Units).To(BeEmpty())
			},
			Entry("for a corrected label", "K", "bar", nil),
			Entry("that keep accepts", "", "bar", func(holder gorp.Target) bool {
				return holder.Table == string(resource.TypeCalculation)
			}),
		)

		It("Should keep the units of a copy for the channels that it reads", func(
			ctx SpecContext,
		) {
			label(ctx, in, "", "K", nil)
			out, other := createVirtual(ctx, "out"), createVirtual(ctx, "unread")
			kept := channel.UnitUse{Channel: in.Key(), Unit: ignored}
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return in + 50psi",
				Units: []channel.UnitUse{
					kept,
					{Channel: other.Key(), Unit: ignored},
				},
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(stored(ctx, c.Key).Units).To(ConsistOf(kept))
		})
	})

	Describe("Primary", func() {
		// stored creates a stored channel, and writes each of stretches to it with its
		// own writer, so each is a stretch of its own.
		stored := func(
			ctx SpecContext,
			name string,
			stretches ...[]telem.TimeStamp,
		) channel.Channel {
			GinkgoHelper()
			data := createChannel(ctx, channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
			})
			for _, stamps := range stretches {
				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           channel.Keys{data.Key()},
					Start:          stamps[0],
					Sync:           new(true),
					ControlSubject: control.Subject{Name: "primary"},
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[data.Key()], data.Key()},
					[]telem.Series{
						telem.NewSeriesV(stamps...),
						telem.MakeSeries(telem.Float32T, len(stamps)),
					},
				))).To(BeTrue())
				_, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			return data
		}
		// storePrimary stores the calculation of key with primary, unchecked.
		storePrimary := func(
			ctx SpecContext,
			key calculation.Key,
			primary *channel.Key,
		) {
			GinkgoHelper()
			Expect(gorp.NewUpdate[calculation.Key, *calculation.Calculation]().
				Where(gorp.MatchKeys[calculation.Key, *calculation.Calculation](key)).
				Change(func(
					_ gorp.Context,
					c *calculation.Calculation,
				) *calculation.Calculation {
					c.Primary = primary
					return c
				}).
				Exec(ctx, node.DB)).To(Succeed())
		}
		// every returns 17 stamps, span apart, from start. Their 16 gaps are all that
		// the rate of an input counts.
		every := func(start telem.TimeStamp, span telem.TimeSpan) []telem.TimeStamp {
			stamps := make([]telem.TimeStamp, 17)
			for i := range stamps {
				stamps[i] = start.Add(span * telem.TimeSpan(i))
			}
			return stamps
		}
		// calculated creates a calculation of expression and returns its output.
		calculated := func(ctx SpecContext, name, expression string) channel.Channel {
			GinkgoHelper()
			var created []channel.Channel
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				created, err = svc.NewWriter(tx).CreateOutput(
					ctx,
					&calculation.Calculation{Expression: expression},
					channel.Channel{Name: name},
				)
				return err
			})).To(Succeed())
			return created[0]
		}
		// apply applies acts to the calculation with key, and returns the actions it
		// computed.
		apply := func(
			ctx SpecContext,
			key calculation.Key,
			acts ...calculation.Action,
		) []calculation.Action {
			GinkgoHelper()
			var computed []calculation.Action
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				computed, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
				return err
			})).To(Succeed())
			return computed
		}
		setExpression := func(expression string) calculation.Action {
			return calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: expression},
			)
		}
		start := 10 * telem.SecondTS

		DescribeTable("Should store no primary when the calculation names none",
			func(ctx SpecContext, expression string) {
				stored(ctx, "slow", every(start, telem.Second))
				stored(ctx, "fast", every(start, 100*telem.Millisecond))
				createVirtual(ctx, "live")
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{Output: out.Key(), Expression: expression}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(c.Primary).To(BeNil())
				Expect(retrieve(ctx, out.Key())[0].Primary).To(BeNil())
			},
			Entry("and reads one channel", "return fast * 2"),
			Entry("and reads several channels", "return slow + fast + live"),
			Entry("and reads no channel", "return 2"),
		)

		Describe("Calculated inputs", func() {
			// chains creates calculations whose reads reach a stored channel or not,
			// and returns each channel by name.
			chains := func(ctx SpecContext) map[string]channel.Channel {
				GinkgoHelper()
				createVirtual(ctx, "a")
				createVirtual(ctx, "b")
				stored(ctx, "empty")
				level := createChannel(ctx, channel.Channel{
					Name:     "level",
					DataType: telem.BooleanT,
				})
				var reset []channel.Channel
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
					reset, err = svc.NewWriter(tx).CreateOutput(
						ctx,
						&calculation.Calculation{
							Expression: "return a * 2",
							Operations: []calculation.Operation{{
								Variant: calculation.MaxOperation{
									Window: calculation.Window{Reset: new(level.Key())},
								},
							}},
						},
						channel.Channel{Name: "sum_reset"},
					)
					return err
				})).To(Succeed())
				chs := map[string]channel.Channel{"sum_reset": reset[0]}
				chs["live"] = createVirtual(ctx, "live")
				chs["sum_virtual"] = calculated(ctx, "sum_virtual", "return a + b")
				chs["calc_stored"] = calculated(ctx, "calc_stored", "return empty * 2")
				chs["calc_nested"] = calculated(
					ctx,
					"calc_nested",
					"return calc_stored + 1",
				)
				return chs
			}

			DescribeTable(
				"Should give no clock to a channel with no index, or to a calculation "+
					"whose reads reach no stored channel",
				func(ctx SpecContext, names, want []string) {
					chs := chains(ctx)
					keys := make(channel.Keys, len(names))
					for i, name := range names {
						keys[i] = chs[name].Key()
					}
					clocks := MustSucceed(svc.Clocks(ctx, node.DB, keys))
					Expect(clocks).To(HaveLen(len(names)))
					var unclocked []string
					for i, name := range names {
						if clocks[keys[i]] == 0 {
							unclocked = append(unclocked, name)
						}
					}
					Expect(unclocked).To(Equal(want))
				},
				Entry(
					"among calculations and channels",
					[]string{
						"live",
						"sum_virtual",
						"calc_stored",
						"calc_nested",
						"sum_reset",
					},
					[]string{"live", "sum_virtual", "sum_reset"},
				),
				Entry("among no calculations", []string{"live"}, []string{"live"}),
			)

			It(
				"Should give a calculation of one input the clock of that input",
				func(ctx SpecContext) {
					chs := chains(ctx)
					var empty channel.Channel
					Expect(channels.NewRetrieve().
						Where(channel.MatchNames("empty")).
						Entry(&empty).
						Exec(ctx, node.DB)).To(Succeed())
					keys := channel.Keys{
						chs["live"].Key(),
						chs["sum_virtual"].Key(),
						chs["calc_stored"].Key(),
						chs["calc_nested"].Key(),
						chs["sum_reset"].Key(),
						empty.Key(),
					}
					Expect(MustSucceed(svc.Clocks(ctx, node.DB, keys))).To(Equal(
						map[channel.Key]channel.Key{
							chs["live"].Key():        0,
							chs["sum_virtual"].Key(): 0,
							chs["calc_stored"].Key(): compiler.PickedClock,
							chs["calc_nested"].Key(): compiler.PickedClock,
							chs["sum_reset"].Key():   0,
							empty.Key():              0,
						},
					))
				},
			)

			It(
				"Should give a calculation of several inputs a clock of its own when one "+
					"of them has a clock",
				func(ctx SpecContext) {
					chs := chains(ctx)
					mixed := calculated(ctx, "mixed", "return live + calc_stored")
					through := calculated(ctx, "through", "return mixed * 2")
					Expect(MustSucceed(svc.Clocks(ctx, node.DB, channel.Keys{
						mixed.Key(),
						through.Key(),
						chs["sum_virtual"].Key(),
					}))).To(Equal(map[channel.Key]channel.Key{
						mixed.Key():              compiler.OwnClock(mixed.Key()),
						through.Key():            compiler.OwnClock(mixed.Key()),
						chs["sum_virtual"].Key(): 0,
					}))
				},
			)

			It(
				"Should give a calculation of several stored inputs a clock of its own",
				func(ctx SpecContext) {
					for _, name := range []string{"left", "right"} {
						createChannel(ctx, channel.Channel{
							Name:     name,
							DataType: telem.Float32T,
						})
					}
					out := calculated(ctx, "out", "return left - right")
					Expect(
						MustSucceed(svc.Clocks(ctx, node.DB, channel.Keys{out.Key()})),
					).
						To(Equal(map[channel.Key]channel.Key{
							out.Key(): compiler.OwnClock(out.Key()),
						}))
				},
			)

			It(
				"Should give a calculation whose primary it does not read the clock of "+
					"its one read",
				func(ctx SpecContext) {
					stored(ctx, "empty")
					other := stored(ctx, "other")
					live := createVirtual(ctx, "live")
					out := calculated(ctx, "out", "return empty * 2")
					for _, primary := range []channel.Channel{other, live} {
						storePrimary(
							ctx,
							retrieve(ctx, out.Key())[0].Key,
							new(primary.Key()),
						)
						Expect(MustSucceed(svc.Clocks(
							ctx,
							node.DB,
							channel.Keys{out.Key()},
						))).To(Equal(map[channel.Key]channel.Key{
							out.Key(): compiler.PickedClock,
						}))
					}
				},
			)

			It("Should give no clock to a key with no channel", func(ctx SpecContext) {
				Expect(MustSucceed(svc.Clocks(
					ctx,
					node.DB,
					channel.Keys{channel.Key(999_999_999)},
				))).To(BeEmpty())
			})

			It("Should give no clocks to no keys", func(ctx SpecContext) {
				Expect(MustSucceed(svc.Clocks(ctx, node.DB, nil))).To(BeEmpty())
			})

			It(
				"Should refuse a named calculated primary that reaches no stored channel "+
					"beside an input with stored timestamps",
				func(ctx SpecContext) {
					chs := chains(ctx)
					out := createVirtual(ctx, "out")
					c := calculation.Calculation{
						Output:     out.Key(),
						Expression: "return sum_virtual + calc_stored",
						Primary:    new(chs["sum_virtual"].Key()),
					}
					Expect(create(ctx, &c)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"channel sum_virtual has no stored timestamps, so it cannot time "+
								"the calculation while channel calc_stored has them",
						)),
					))
					Expect(retrieve(ctx, out.Key())).To(BeEmpty())
				},
			)
		})

		It("Should keep a named primary", func(ctx SpecContext) {
			slow := stored(ctx, "slow", every(start, telem.Second))
			stored(ctx, "fast", every(start, 100*telem.Millisecond))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return fast + slow",
				Primary:    new(slow.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(slow.Key())))
		})

		It("Should refuse a named primary with no stored timestamps beside an input "+
			"with them",
			func(ctx SpecContext) {
				live := createVirtual(ctx, "live")
				stored(ctx, "empty")
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return live + empty",
					Primary:    new(live.Key()),
				}
				err := create(ctx, &c)
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"channel live has no stored timestamps, so it cannot time the "+
							"calculation while channel empty has them",
					)),
				))
				Expect(MustBeOK(errors.AsType[validate.PathError](err)).Path).
					To(Equal([]string{"primary"}))
				Expect(retrieve(ctx, out.Key())).To(BeEmpty())
			})

		It("Should keep a named stored primary with no index beside an input with one",
			func(ctx SpecContext) {
				stored(ctx, "indexed")
				bare := createChannel(ctx, channel.Channel{
					Name:     "bare",
					DataType: telem.Float32T,
				})
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return indexed + bare",
					Primary:    new(bare.Key()),
				}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(bare.Key())))
			})

		It("Should keep a named primary that a stored channel with no index times "+
			"beside an input with an index", func(ctx SpecContext) {
			stored(ctx, "indexed")
			createChannel(ctx, channel.Channel{Name: "bare", DataType: telem.Float32T})
			scaled := calculated(ctx, "scaled", "return bare * 2")
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return indexed + scaled",
				Primary:    new(scaled.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(scaled.Key())))
			Expect(MustSucceed(svc.Clocks(ctx, node.DB, channel.Keys{
				scaled.Key(),
				out.Key(),
			}))).To(Equal(map[channel.Key]channel.Key{
				scaled.Key(): compiler.PickedClock,
				out.Key():    compiler.PickedClock,
			}))
		})

		DescribeTable("Should remove a stored primary that a new text cannot keep",
			func(ctx SpecContext, expression, primary, next string) {
				inputs := map[string]channel.Channel{
					"live": createVirtual(ctx, "live"),
					"fast": stored(ctx, "fast"),
					"slow": stored(ctx, "slow"),
				}
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: expression,
					Primary:    new(inputs[primary].Key()),
				}
				Expect(create(ctx, &c)).To(Succeed())
				computed := apply(ctx, c.Key, setExpression(next))
				Expect(retrieve(ctx, out.Key())[0].Primary).To(BeNil())
				Expect(computed).To(ContainElement(calculation.NewRemoveAction(
					calculation.RemovePayload{Key: "primary"},
				)))
			},
			Entry("when the new text no longer reads it",
				"return fast + slow", "fast", "return slow * 2"),
			Entry("when it has no stored timestamps beside an input with them",
				"return live", "live", "return live + fast"),
		)

		It("Should store the primary that a save names with its text", func(
			ctx SpecContext,
		) {
			fast, slow := stored(ctx, "fast"), stored(ctx, "slow")
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return fast",
				Primary:    new(fast.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			apply(
				ctx,
				c.Key,
				setExpression("return slow * 2"),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary"},
					Value: new(slow.Key()),
				}),
			)
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(slow.Key())))
		})

		DescribeTable("Should refuse a save that sets the stored primary",
			func(ctx SpecContext, expression, primary, next, message string) {
				inputs := map[string]channel.Channel{
					"live": createVirtual(ctx, "live"),
					"fast": stored(
						ctx,
						"fast",
						every(start, 100*telem.Millisecond),
					),
					"slow": stored(ctx, "slow", every(start, telem.Second)),
				}
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: expression,
					Primary:    new(inputs[primary].Key()),
				}
				Expect(create(ctx, &c)).To(Succeed())
				err := node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(
						ctx,
						c.Key,
						setExpression(next),
						calculation.NewSetAction(calculation.SetPayload{
							Path:  []string{"primary"},
							Value: new(inputs[primary].Key()),
						}),
					)
					return err
				})
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(MustBeOK(errors.AsType[validate.PathError](err)).Path).
					To(Equal([]string{"primary"}))
				Expect(retrieve(ctx, out.Key())[0].Expression).To(Equal(expression))
			},
			Entry("when the new expression no longer reads it",
				"return fast + slow", "slow", "return fast * 2",
				"not a channel that the expression reads"),
			Entry("when it has no stored timestamps beside an input with them",
				"return live", "live", "return live + fast",
				"channel live has no stored timestamps, so it cannot time the "+
					"calculation while channel fast has them"),
		)

		It("Should keep a primary that the new text still reads", func(
			ctx SpecContext,
		) {
			fast := stored(ctx, "fast")
			stored(ctx, "faster")
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return fast",
				Primary:    new(fast.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			computed := apply(ctx, c.Key, setExpression("return faster + fast"))
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(fast.Key())))
			for _, a := range computed {
				Expect(a.Set).To(Or(BeNil(), HaveField("Path", Not(Equal(
					[]string{"primary"},
				)))))
			}
		})
	})

	Describe("Compile", func() {
		setExpression := func(ctx SpecContext, key calculation.Key, expression string) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(
					ctx,
					key,
					calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{Expression: expression},
					),
				)
				return err
			})
		}

		It("Should keep the diagnostics of a create that does not compile", func(
			ctx SpecContext,
		) {
			out := createVirtual(ctx, "doubled")
			expectDiagnostics(create(ctx, &calculation.Calculation{
				Output:     out.Key(),
				Expression: "return missing * 2",
			}))
		})

		It("Should keep the diagnostics of a new expression that cannot compile", func(
			ctx SpecContext,
		) {
			read, out := createVirtual(ctx, "read"), createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return " + read.Name + " * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			expectDiagnostics(setExpression(ctx, c.Key, "return missing * 2"))
		})

		It("Should fail on an expression that does not compile", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return missing * 2",
			}
			Expect(create(ctx, &c)).To(MatchError(ContainSubstring("missing")))
			Expect(retrieve(ctx, out.Key())).To(BeEmpty())
		})

		It("Should fail on a primary that the expression does not read", func(
			ctx SpecContext,
		) {
			read, other := createVirtual(ctx, "read"), createVirtual(ctx, "other")
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return read * 2",
				Primary:    new(other.Key()),
			}
			Expect(create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("not a channel that the expression reads")),
			))
			c.Primary = new(read.Key())
			Expect(create(ctx, &c)).To(Succeed())
		})

		It("Should fail on an applied primary that the expression does not read", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "read")
			other := createVirtual(ctx, "other")
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return read * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, c.Key, calculation.NewSetAction(
					calculation.SetPayload{
						Path:  []string{"primary"},
						Value: other.Key(),
					},
				))
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("not a channel that the expression reads")),
			))
			Expect(retrieve(ctx, out.Key())[0].Primary).To(BeNil())
		})

		It("Should give the output the data type of the expression", func(
			ctx SpecContext,
		) {
			createChannel(ctx, channel.Channel{
				Name:     "wide",
				DataType: telem.Int64T,
				Virtual:  true,
			})
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return wide * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			var stored channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(out.Key())).
				Entry(&stored).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(stored.DataType).To(Equal(telem.Int64T))
		})

		It("Should refuse an expression that returns no value", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			Expect(create(ctx, &calculation.Calculation{
				Output:     out.Key(),
				Expression: "x := 1",
			})).To(MatchError(ContainSubstring("returns no value")))
		})

		It("Should type an output with no data type when its expression changes", func(
			ctx SpecContext,
		) {
			untyped := channel.Channel{
				Name:    "untyped",
				RawKey:  channel.FreeKey + 9001,
				Virtual: true,
			}
			Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
				Entry(&untyped).
				Exec(ctx, node.DB)).To(Succeed())
			// A shipped Core could store an expression that returns no value.
			c := calculation.Calculation{
				Key:        uuid.New(),
				Output:     untyped.Key(),
				Expression: "x := 1",
			}
			Expect(gorp.NewCreate[calculation.Key, *calculation.Calculation]().
				Entry(&c).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(setExpression(ctx, c.Key, "return 1")).To(Succeed())
			var stored channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(untyped.Key())).
				Entry(&stored).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(stored.DataType).To(Equal(telem.Int64T))
		})

		It("Should fail on an edit after which calculations read each other", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "base")
			first := calculation.Calculation{
				Output:     createVirtual(ctx, "first").Key(),
				Expression: "return base * 2",
			}
			Expect(create(ctx, &first)).To(Succeed())
			second := calculation.Calculation{
				Output:     createVirtual(ctx, "second").Key(),
				Expression: "return first + 1",
			}
			Expect(create(ctx, &second)).To(Succeed())
			Expect(
				setExpression(ctx, first.Key, "return second * 2"),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("first -> second -> first")),
			))
			Expect(
				retrieve(ctx, first.Output)[0].Expression,
			).To(Equal("return base * 2"))
		})

		It("Should fail on an edit after which a calculation reads a stored one "+
			"with no value that reads it", func(ctx SpecContext) {
			createVirtual(ctx, "base")
			first := calculation.Calculation{
				Output:     createVirtual(ctx, "first").Key(),
				Expression: "return base * 2",
			}
			Expect(create(ctx, &first)).To(Succeed())
			// A shipped Core could store an expression that returns no value.
			stale := calculation.Calculation{
				Key:        uuid.New(),
				Output:     createVirtual(ctx, "stale").Key(),
				Expression: "x := first * 2",
			}
			Expect(gorp.NewCreate[calculation.Key, *calculation.Calculation]().
				Entry(&stale).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(
				setExpression(ctx, first.Key, "return stale * 2"),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("first -> stale -> first")),
			))
		})
	})

	Describe("WithAllowed", func() {
		It("Should name no channel of a cycle through a channel that allowed refuses",
			func(ctx SpecContext) {
				createVirtual(ctx, "base")
				first := calculation.Calculation{
					Output:     createVirtual(ctx, "first").Key(),
					Expression: "return base * 2",
				}
				Expect(create(ctx, &first)).To(Succeed())
				second := calculation.Calculation{
					Output:     createVirtual(ctx, "second").Key(),
					Expression: "return first + 1",
				}
				Expect(create(ctx, &second)).To(Succeed())
				third := calculation.Calculation{
					Output:     createVirtual(ctx, "third").Key(),
					Expression: "return second + 1",
				}
				Expect(create(ctx, &third)).To(Succeed())
				edit := func(allowed func(resource.ID) bool) error {
					return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := svc.NewWriter(tx).
							WithAllowed(allowed).
							Apply(ctx, first.Key, calculation.NewSetExpressionAction(calculation.SetExpressionPayload{Expression: "return third * 2"}))
						return err
					})
				}
				hidden := channel.ResourceID(second.Output)
				Expect(edit(func(id resource.ID) bool { return id != hidden })).
					To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring("lead back to its output")),
						Not(MatchError(validate.ErrValidation)),
						Not(MatchError(ContainSubstring("first"))),
						Not(MatchError(ContainSubstring("second"))),
						Not(MatchError(ContainSubstring(first.Output.String()))),
						Not(MatchError(ContainSubstring(second.Output.String()))),
					))
				Expect(edit(func(resource.ID) bool { return true })).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("first -> third -> second -> first")),
				))
			})

		It("Should suggest no channel that allowed refuses", func(ctx SpecContext) {
			hidden := createVirtual(ctx, "pressure_hidden")
			out := createVirtual(ctx, "doubled")
			compile := func(allowed func(resource.ID) bool) error {
				return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).WithAllowed(allowed).Create(
						ctx,
						&calculation.Calculation{
							Output:     out.Key(),
							Expression: "return pressure_hidde * 2",
						},
					)
				})
			}
			refused := channel.ResourceID(hidden.Key())
			Expect(compile(func(id resource.ID) bool { return id != refused })).
				To(SatisfyAll(
					MatchError(ContainSubstring("pressure_hidde")),
					Not(MatchError(ContainSubstring("pressure_hidden"))),
					Not(MatchError(ContainSubstring("open it in the editor"))),
				))
			Expect(compile(func(resource.ID) bool { return true })).To(
				MatchError(ContainSubstring("did you mean: pressure_hidden")),
			)
		})
	})

	Describe("Delete", func() {
		It("Should keep the output of a deleted calculation", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
			Expect(retrieve(ctx, out.Key())).To(BeEmpty())
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(out.Key())).
				Exists(ctx, node.DB)).To(BeTrue())
		})

		It("Should delete the calculation of a deleted output", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Delete(ctx, out.Key(), false)
			})).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(calculation.MatchKeys(c.Key)).
				Exists(ctx, node.DB)).To(BeFalse())
		})
	})
})
