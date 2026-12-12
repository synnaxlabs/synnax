// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	dnode "github.com/synnaxlabs/synnax/pkg/distribution/node"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	acttestutil "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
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
	pathErr := MustBeOk(errors.AsType[validate.PathError](err))
	Expect(pathErr.Path).To(Equal([]string{"expression"}))
}

var _ = Describe("Writer", func() {
	var (
		node     disttestutil.Node
		groups   *group.Service
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		statuses := MustSucceed(
			status.OpenService(ctx, status.ServiceConfig{DB: node.DB}),
		)
		DeferCleanup(func() { Expect(statuses.Close()).To(Succeed()) })
		groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: channeltestutil.NameRules(),
		}))
		channels = MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
			AnnounceLinked: func(
				ctx context.Context,
				tx gorp.Tx,
				w channel.Writer,
				keys ...channel.Key,
			) error {
				return svc.AnnounceOutputs(ctx, tx, w, keys...)
			},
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
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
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
	) map[channel.Key]channel.Created {
		created := make(map[channel.Key]channel.Created)
		for _, batch := range rec.Snapshot() {
			for _, a := range batch.Actions {
				if a.Create != nil {
					created[batch.Key] = a.Create.Channel
				}
			}
		}
		return created
	}
	// announcedOf returns, by channel, each expression that the batches of rec set, in
	// order.
	announcedOf := func(
		rec *acttestutil.Recorder[channel.Key, channel.Action],
	) map[channel.Key][]string {
		GinkgoHelper()
		announced := make(map[channel.Key][]string)
		for _, batch := range rec.Snapshot() {
			for _, a := range batch.Actions {
				if a.Set == nil || !slices.Equal(a.Set.Path, []string{"expression"}) {
					continue
				}
				expression, ok := a.Set.Value.(string)
				Expect(ok).To(BeTrue())
				announced[batch.Key] = append(announced[batch.Key], expression)
			}
		}
		return announced
	}
	// fieldsOf returns the channel actions that set the calculation fields of the
	// output of c to those of c.
	fieldsOf := func(c calculation.Calculation) []channel.Action {
		return []channel.Action{
			channel.NewSetAction(channel.SetPayload{
				Path:  []string{"expression"},
				Value: c.Expression,
			}),
			channel.NewSetAction(channel.SetPayload{
				Path:  []string{"operations"},
				Value: calculation.ToChannelOperations(c.Operations),
			}),
			channel.NewSetAction(channel.SetPayload{
				Path:  []string{"calculation"},
				Value: &c.Key,
			}),
		}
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
			index := createChannel(ctx, channel.Channel{
				Name:     "time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			})
			stored := createChannel(ctx, channel.Channel{
				Name:       "pressure",
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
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
		It("Should send the calculation fields of the output on its channel stream "+
			"with the dispatch key of the edit", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channels.Actions().OnChange(rec.Record))
			window := calculation.Window{Duration: telem.Second}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).WithDispatchKey("calculation-api").Apply(
					ctx,
					c.Key,
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"expression"},
						Value: "return 4",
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
			Expect(next.Expression).To(Equal("return 4"))
			Expect(rec.Snapshot()).To(ConsistOf(SatisfyAll(
				HaveField("Key", out.Key()),
				HaveField("DispatchKey", "calculation-api"),
				HaveField("Actions", Equal(fieldsOf(next))),
			)))
		})

		It("Should set the expression of a calculation", func(ctx SpecContext) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, c.Key, calculation.NewSetAction(
					calculation.SetPayload{
						Path:  []string{"expression"},
						Value: "return 4",
					},
				))
				return err
			})).To(Succeed())
			Expect(retrieve(ctx, out.Key())[0].Expression).To(Equal("return 4"))
		})

		It("Should store the reads of a new expression", func(ctx SpecContext) {
			createVirtual(ctx, "first")
			second := createVirtual(ctx, "second")
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return first * 2",
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, c.Key, calculation.NewSetAction(
					calculation.SetPayload{
						Path:  []string{"expression"},
						Value: "return second * 2",
					},
				))
				return err
			})).To(Succeed())
			Expect(retrieve(ctx, out.Key())[0].Reads).
				To(Equal([]channel.Key{second.Key()}))
		})

		It("Should keep a calculation whose new expression is empty", func(
			ctx SpecContext,
		) {
			out := createVirtual(ctx, "doubled")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 2"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, c.Key, calculation.NewSetAction(
					calculation.SetPayload{Path: []string{"expression"}, Value: ""},
				))
				return err
			})).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, out.Key())).To(ConsistOf(c))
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
						calculation.NewSetAction(calculation.SetPayload{
							Path:  []string{"expression"},
							Value: expression,
						}),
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
	})

	Describe("ApplyTo", func() {
		expression := func(e string) func(calculation.Calculation) calculation.Action {
			return func(calculation.Calculation) calculation.Action {
				return calculation.NewSetAction(
					calculation.SetPayload{Path: []string{"expression"}, Value: e},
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
					computed = MustSucceed(svc.NewWriter(tx).ApplyTo(
						ctx,
						c,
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
					svc.NewWriter(tx).ApplyTo(ctx, c, expression("return 4")(c)),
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
					Expect(svc.NewWriter(tx).ApplyTo(ctx, c, act(c))).Error().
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
		)
	})

	Describe("Announcements", func() {
		It(
			"Should announce the calculation of a stored output that a create links to "+
				"an index, and hold none in its create",
			func(
				ctx SpecContext,
			) {
				createVirtual(ctx, "wide")
				stored := createChannel(ctx, channel.Channel{
					Name:        "stored",
					DataType:    telem.Float32T,
					Virtual:     true,
					Leaseholder: dnode.KeyFree,
				})
				Expect(stored.LocalIndex).To(BeZero())
				c := calculation.Calculation{
					Output:     stored.Key(),
					Expression: "return wide * 2",
				}
				Expect(create(ctx, &c)).To(Succeed())
				rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
				DeferCleanup(channels.Actions().OnChange(rec.Record))
				again := channel.Channel{
					Name:        "stored",
					DataType:    telem.Float32T,
					Virtual:     true,
					Leaseholder: dnode.KeyFree,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Create(
						ctx,
						&again,
						channel.RetrieveIfNameExists(),
						channel.FreeIndex(),
					)
				})).To(Succeed())
				Expect(again.Key()).To(Equal(stored.Key()))
				Expect(again.LocalIndex).ToNot(BeZero())
				Expect(createdOf(rec)[stored.Key()].Expression).To(BeEmpty())
				Expect(announcedOf(rec)[stored.Key()]).
					To(Equal([]string{"return wide * 2"}))
			},
		)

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
					To(Equal([]string{"return wide * 2"}))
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
			Expect(announcedOf(rec)).To(Equal(map[channel.Key][]string{
				output.Key(): {""},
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
				return calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"expression"},
					Value: expression,
				})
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
		// that ops returns for a reset channel. It records the channel actions of the
		// action that act returns for that channel, and returns them with the stored
		// calculation.
		edit := func(
			ctx SpecContext,
			ops func(reset channel.Key) []calculation.Operation,
			act func(reset channel.Key) calculation.Action,
		) ([]actions.Scoped[channel.Key, channel.Action], calculation.Calculation) {
			GinkgoHelper()
			createVirtual(ctx, "wide")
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

		DescribeTable("Should announce the calculation fields of an edit that changes "+
			"them",
			func(ctx SpecContext, act func(channel.Key) calculation.Action) {
				batches, next := edit(ctx, none, act)
				Expect(batches).To(ConsistOf(SatisfyAll(
					HaveField("Key", next.Output),
					HaveField("Actions", Equal(fieldsOf(next))),
				)))
			},
			Entry("of the expression", setExpression("return wide * 3")),
			Entry("of the operations alone", setOperations(
				func(channel.Key) []calculation.Operation {
					return []calculation.Operation{{Variant: calculation.AvgOperation{
						Window: calculation.Window{Duration: telem.Second},
					}}}
				},
			)),
		)

		DescribeTable("Should announce nothing for an edit that keeps the expression "+
			"and the operations",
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
		)

		It("Should announce nothing for a channel that no calculation writes", func(
			ctx SpecContext,
		) {
			rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
			DeferCleanup(channels.Actions().OnChange(rec.Record))
			plain := createVirtual(ctx, "plain")
			Expect(
				createdOf(rec)[plain.Key()],
			).To(Equal(channel.Created{Channel: plain}))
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
			"Should make a virtual output typed by the expression, with a free index",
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
				var output, index channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(c.Output)).
					Entry(&output).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(output.Name).To(Equal("doubled"))
				Expect(output.Virtual).To(BeTrue())
				Expect(output.DataType).To(Equal(telem.Int64T))
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(output.Index())).
					Entry(&index).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(index.Name).To(Equal("doubled_time"))
				Expect(index.IsIndex).To(BeTrue())
				Expect(index.Virtual).To(BeTrue())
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
					IsIndex:     true,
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
			Expect(output.IsIndex).To(BeFalse())
			Expect(output.Virtual).To(BeTrue())
		})

		It(
			"Should hold no calculation in the creates of the output and its index, and "+
				"announce it for the output",
			func(
				ctx SpecContext,
			) {
				createVirtual(ctx, "wide")
				rec := &acttestutil.Recorder[channel.Key, channel.Action]{}
				DeferCleanup(channels.Actions().OnChange(rec.Record))
				window := calculation.Window{Duration: telem.Second}
				c := calculation.Calculation{
					Expression: "return wide * 2",
					Operations: []calculation.Operation{
						{Variant: calculation.AvgOperation{Window: window}},
					},
				}
				Expect(createOutput(ctx, &c, "doubled")).To(Succeed())
				created := createdOf(rec)
				Expect(created).To(HaveLen(2))
				output := created[c.Output]
				Expect(output.Expression).To(BeEmpty())
				Expect(output.Operations).To(BeEmpty())
				Expect(
					announcedOf(rec)[c.Output],
				).To(Equal([]string{"return wide * 2"}))
				Expect(rec.Snapshot()).To(ContainElement(SatisfyAll(
					HaveField("Key", c.Output),
					HaveField(
						"Actions",
						ContainElement(HaveField("Set", HaveValue(Equal(
							channel.SetPayload{
								Path: []string{"operations"},
								Value: []channel.Operation{
									{
										Type:     channel.OperationTypeAvg,
										Duration: telem.Second,
									},
								},
							},
						)))),
					),
				)))
				index := created[output.Index()]
				Expect(index.IsIndex).To(BeTrue())
				Expect(index.Expression).To(BeEmpty())
				Expect(index.Operations).To(BeEmpty())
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

	Describe("Compile", func() {
		apply := func(ctx SpecContext, key calculation.Key, path string, value any) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, key, calculation.NewSetAction(
					calculation.SetPayload{Path: []string{path}, Value: value},
				))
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
			expectDiagnostics(apply(ctx, c.Key, "expression", "return missing * 2"))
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
				Name:        "untyped",
				Leaseholder: dnode.KeyFree,
				LocalKey:    9001,
				Virtual:     true,
			}
			Expect(gorp.NewCreate[channel.Key, channel.Channel]().
				Entry(&untyped).
				Exec(ctx, node.DB)).To(Succeed())
			// A shipped Core could store an expression that returns no value.
			c := calculation.Calculation{
				Key:        uuid.New(),
				Output:     untyped.Key(),
				Expression: "x := 1",
			}
			Expect(gorp.NewCreate[calculation.Key, calculation.Calculation]().
				Entry(&c).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(apply(ctx, c.Key, "expression", "return 1")).To(Succeed())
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
				apply(ctx, first.Key, "expression", "return second * 2"),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("first -> second -> first")),
			))
			Expect(
				retrieve(ctx, first.Output)[0].Expression,
			).To(Equal("return base * 2"))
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
				edit := func(allowed func(resource.ID) bool) error {
					return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := svc.NewWriter(tx).
							WithAllowed(allowed).
							Apply(ctx, first.Key, calculation.NewSetAction(
								calculation.SetPayload{
									Path:  []string{"expression"},
									Value: "return second * 2",
								},
							))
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
					MatchError(ContainSubstring("first -> second -> first")),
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
