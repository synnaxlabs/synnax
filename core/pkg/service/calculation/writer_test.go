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
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	dnode "github.com/synnaxlabs/synnax/pkg/distribution/node"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	acttestutil "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv2 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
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
		statuses *status.Service
		svc      *calculation.Service
		// handled holds each error that svc gives to its error handler.
		handled []error
	)
	BeforeEach(func(ctx SpecContext) {
		handled = nil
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
			DB:           node.DB,
			Channel:      channels,
			Framer:       node.Framer,
			ErrorHandler: func(err error) { handled = append(handled, err) },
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
			window := calculation.Window{Duration: telem.Second}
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

		It("Should store the result and return a set of its new reads and primary",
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
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"primary"},
						Value: second.Key(),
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
			"Should announce the calculation of a stored output that a create links to "+
				"an index",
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
				Expect(announcedOf(rec)[stored.Key()]).
					To(Equal([]*uuid.UUID{&c.Key}))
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
						Window: calculation.Window{Duration: telem.Second},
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
			"Should create the output and its index, and announce the calculation for "+
				"the output",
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
				Expect(announcedOf(rec)).To(Equal(map[channel.Key][]*uuid.UUID{
					c.Output: {&c.Key},
				}))
				Expect(created[output.Index()].IsIndex).To(BeTrue())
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

	Describe("Primary", func() {
		// stored creates a stored channel and its index, and writes each of stretches
		// to the index with its own writer, so each is a stretch of its own.
		stored := func(
			ctx SpecContext,
			name string,
			stretches ...[]telem.TimeStamp,
		) channel.Channel {
			GinkgoHelper()
			index := createChannel(ctx, channel.Channel{
				Name:     name + "_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			})
			for _, stamps := range stretches {
				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           channel.Keys{index.Key()},
					Start:          stamps[0],
					Sync:           new(true),
					ControlSubject: control.Subject{Name: "primary"},
				}))
				Expect(w.Write(frame.NewUnary(
					index.Key(),
					telem.NewSeriesV(stamps...),
				))).To(BeTrue())
				_, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			return createChannel(ctx, channel.Channel{
				Name:       name,
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			})
		}
		// clearPrimary stores the calculation of key with no primary, as before the
		// upgrade.
		clearPrimary := func(ctx SpecContext, key calculation.Key) {
			GinkgoHelper()
			Expect(gorp.NewUpdate[calculation.Key, *calculation.Calculation]().
				Where(gorp.MatchKeys[calculation.Key, *calculation.Calculation](key)).
				Change(func(
					_ gorp.Context,
					c *calculation.Calculation,
				) *calculation.Calculation {
					c.Primary = nil
					return c
				}).
				Exec(ctx, node.DB)).To(Succeed())
		}
		// every returns n stamps, span apart, from start.
		every := func(
			start telem.TimeStamp,
			span telem.TimeSpan,
			n int,
		) []telem.TimeStamp {
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = start.Add(span * telem.TimeSpan(i))
			}
			return stamps
		}
		// primaryOf creates a calculation of expression and returns its primary.
		primaryOf := func(ctx SpecContext, expression string) *channel.Key {
			GinkgoHelper()
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{Output: out.Key(), Expression: expression}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(c.Primary).To(Equal(retrieve(ctx, out.Key())[0].Primary))
			return c.Primary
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
		// apply applies acts to the calculation with key in one transaction, and
		// returns the actions it computed and the Repicks of its commit.
		apply := func(
			ctx SpecContext,
			key calculation.Key,
			acts ...calculation.Action,
		) ([]calculation.Action, []calculation.Repick) {
			GinkgoHelper()
			var (
				mu      sync.Mutex
				repicks []calculation.Repick
			)
			disconnect := node.DB.Observe().OnChange(
				func(_ context.Context, c gorp.Commit) {
					mu.Lock()
					defer mu.Unlock()
					repicks = append(repicks, svc.Repicks(c)...)
				},
			)
			var computed []calculation.Action
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				computed, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
				return err
			})).To(Succeed())
			disconnect()
			mu.Lock()
			defer mu.Unlock()
			return computed, repicks
		}
		setExpression := func(expression string) calculation.Action {
			return calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: expression},
			)
		}
		start := 10 * telem.SecondTS

		It("Should pick the input with the smallest median interval", func(
			ctx SpecContext,
		) {
			slow := stored(ctx, "slow", every(start, telem.Second, 17))
			fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			Expect(slow.Key()).To(BeNumerically("<", fast.Key()))
			Expect(primaryOf(ctx, "return slow + fast")).To(Equal(new(fast.Key())))
		})

		It("Should pick the first input in the text on a tie, though its key is larger",
			func(ctx SpecContext) {
				a := stored(ctx, "a", every(start, telem.Second, 17))
				b := stored(ctx, "b", every(start, telem.Second, 17))
				Expect(b.Key()).To(BeNumerically(">", a.Key()))
				Expect(primaryOf(ctx, "return b + a")).To(Equal(new(b.Key())))
			})

		It("Should rate an input by its newest 17 samples", func(ctx SpecContext) {
			// The 20 samples at 100 ms before the newest 17 at 1 s would make the
			// median of all of them 100 ms.
			recent := slices.Concat(
				every(start, 100*telem.Millisecond, 20),
				every(start.Add(3*telem.Second), telem.Second, 17),
			)
			stored(ctx, "recent", recent)
			steady := stored(ctx, "steady", every(start, 500*telem.Millisecond, 17))
			Expect(primaryOf(ctx, "return recent + steady")).
				To(Equal(new(steady.Key())))
		})

		It("Should rate an input with fewer than 17 samples", func(ctx SpecContext) {
			stored(ctx, "slow", every(start, telem.Second, 17))
			few := stored(ctx, "few", every(start, 100*telem.Millisecond, 3))
			Expect(primaryOf(ctx, "return slow + few")).To(Equal(new(few.Key())))
		})

		It("Should rate an input by the samples of its newest stretch", func(
			ctx SpecContext,
		) {
			// 14 samples at 1 Hz, then 3 at 10 Hz in a new stretch, have a median of
			// 100 ms, and of 1 s when the stretches mix.
			restarted := stored(
				ctx,
				"restarted",
				every(start, telem.Second, 14),
				every(start.Add(60*telem.Second), 100*telem.Millisecond, 3),
			)
			stored(ctx, "steady", every(start, 500*telem.Millisecond, 17))
			Expect(primaryOf(ctx, "return steady + restarted")).
				To(Equal(new(restarted.Key())))
		})

		It("Should count an input whose newest stretch holds 1 sample as having no "+
			"stored data", func(ctx SpecContext) {
			stored(
				ctx,
				"restarted",
				every(start, 100*telem.Millisecond, 17),
				every(start.Add(60*telem.Second), telem.Second, 1),
			)
			slow := stored(ctx, "slow", every(start, telem.Second, 17))
			Expect(primaryOf(ctx, "return restarted + slow")).
				To(Equal(new(slow.Key())))
		})

		It("Should pick the first stored input when no input has stored data", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "live")
			s := stored(ctx, "empty")
			Expect(primaryOf(ctx, "return live + empty")).To(Equal(new(s.Key())))
		})

		It("Should count a calculated input as virtual", func(ctx SpecContext) {
			createVirtual(ctx, "live")
			calculated(ctx, "inner", "return live * 2")
			s := stored(ctx, "empty")
			Expect(primaryOf(ctx, "return inner + empty")).To(Equal(new(s.Key())))
		})

		It("Should pick the first calculation that reads a stored channel when every "+
			"input is virtual", func(ctx SpecContext) {
			createVirtual(ctx, "live")
			stored(ctx, "empty")
			inner := calculated(ctx, "inner", "return empty * 2")
			Expect(primaryOf(ctx, "return live + inner")).To(Equal(new(inner.Key())))
		})

		Describe("Calculated inputs", func() {
			// chains creates calculations whose reads reach a stored channel or not,
			// and returns each channel by name.
			chains := func(ctx SpecContext) map[string]channel.Channel {
				GinkgoHelper()
				createVirtual(ctx, "a")
				createVirtual(ctx, "b")
				stored(ctx, "empty")
				resetIndex := createChannel(ctx, channel.Channel{
					Name:     "level_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				})
				level := createChannel(ctx, channel.Channel{
					Name:       "level",
					DataType:   telem.BooleanT,
					LocalIndex: resetIndex.LocalKey,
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
				chs["via_index"] = calculated(
					ctx,
					"via_index",
					"return f32(calc_stored_time)",
				)
				return chs
			}

			DescribeTable(
				"Should pick by whether the reads of a calculated input "+
					"reach a stored channel",
				func(ctx SpecContext, expression, want string) {
					chs := chains(ctx)
					Expect(primaryOf(ctx, expression)).To(Equal(new(chs[want].Key())))
				},
				Entry("a calculation that reaches one beside one that does not",
					"return sum_virtual + calc_stored", "calc_stored"),
				Entry("the first input when no calculation reaches one",
					"return live + sum_virtual", "live"),
				Entry("a calculation that reaches one through another calculation",
					"return sum_virtual + calc_nested", "calc_nested"),
				Entry("not by a stored channel that only resets an operation",
					"return live + sum_reset", "live"),
				Entry(
					"not by a calculation that reads only the index of a calculation "+
						"that reaches one",
					"return via_index + calc_stored",
					"calc_stored",
				),
			)

			DescribeTable(
				"Should give no clock to each calculation whose reads reach no "+
					"stored channel, or to its index",
				func(
					ctx SpecContext,
					names []string,
					want []string,
				) {
					chs := chains(ctx)
					// keysOf names the index of a calculation by the suffix _time.
					keysOf := func(names []string) channel.Keys {
						keys := make(channel.Keys, len(names))
						for i, name := range names {
							if calc, ok := strings.CutSuffix(name, "_time"); ok {
								keys[i] = chs[calc].Index()
							} else {
								keys[i] = chs[name].Key()
							}
						}
						return keys
					}
					Expect(MustSucceed(svc.Unclocked(ctx, node.DB, keysOf(names)))).
						To(Equal(set.New(keysOf(want)...)))
				},
				Entry(
					"among calculations and their indexes",
					[]string{
						"live",
						"sum_virtual",
						"sum_virtual_time",
						"calc_stored",
						"calc_stored_time",
						"calc_nested",
						"sum_reset",
					},
					[]string{"sum_virtual", "sum_virtual_time", "sum_reset"},
				),
				Entry(
					"among indexes whose calculations are not keys",
					[]string{"sum_virtual_time", "calc_stored_time"},
					[]string{"sum_virtual_time"},
				),
			)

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

			It("Should pick by the reads of calculated inputs in the migration", func(
				ctx SpecContext,
			) {
				chs := chains(ctx)
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return sum_virtual + calc_stored",
				}
				Expect(create(ctx, &c)).To(Succeed())
				clearPrimary(ctx, c.Key)
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:         node.DB,
					Namespace:  "primary_chain_spec",
					Migrations: []gorp.Migration{svc.PrimaryMigration()},
				})).To(Succeed())
				Expect(retrieve(ctx, out.Key())[0].Primary).
					To(Equal(new(chs["calc_stored"].Key())))
			})
		})

		It("Should pick the first input when no input has an index", func(
			ctx SpecContext,
		) {
			createVirtual(ctx, "a")
			b := createVirtual(ctx, "b")
			Expect(primaryOf(ctx, "return b + a")).To(Equal(new(b.Key())))
		})

		It("Should pick an index that the same transaction creates", func(
			ctx SpecContext,
		) {
			out := createVirtual(ctx, "out")
			var (
				index channel.Channel
				c     calculation.Calculation
			)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				index = channel.Channel{
					Name:     "fresh_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				if err := channels.NewWriter(tx).Create(ctx, &index); err != nil {
					return err
				}
				c = calculation.Calculation{
					Output:     out.Key(),
					Expression: "return fresh_time",
				}
				return svc.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(index.Key())))
		})

		It("Should pick no primary for an expression that reads no channel", func(
			ctx SpecContext,
		) {
			Expect(primaryOf(ctx, "return 2")).To(BeNil())
		})

		It("Should keep a named primary", func(ctx SpecContext) {
			slow := stored(ctx, "slow", every(start, telem.Second, 17))
			stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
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
				Expect(MustBeOk(errors.AsType[validate.PathError](err)).Path).
					To(Equal([]string{"primary"}))
				Expect(retrieve(ctx, out.Key())).To(BeEmpty())
			})

		It("Should pick again, set the primary, and announce it when the text no "+
			"longer reads the primary", func(ctx SpecContext) {
			stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			slow := stored(ctx, "slow", every(start, telem.Second, 17))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return fast + slow",
			}
			Expect(create(ctx, &c)).To(Succeed())
			computed, repicks := apply(ctx, c.Key, setExpression("return slow * 2"))
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(slow.Key())))
			Expect(computed).To(ContainElement(calculation.NewSetAction(
				calculation.SetPayload{
					Path:  []string{"primary"},
					Value: slow.Key(),
				},
			)))
			Expect(repicks).To(Equal([]calculation.Repick{{
				Output: out.Key(),
				From:   *c.Primary,
				To:     new(slow.Key()),
			}}))
		})

		It("Should pick again when a kept primary has no stored timestamps beside an "+
			"input with them", func(ctx SpecContext) {
			live := createVirtual(ctx, "live")
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{Output: out.Key(), Expression: "return live"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(c.Primary).To(Equal(new(live.Key())))
			fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			computed, repicks := apply(ctx, c.Key, setExpression("return live + fast"))
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(fast.Key())))
			Expect(computed).To(ContainElement(calculation.NewSetAction(
				calculation.SetPayload{
					Path:  []string{"primary"},
					Value: fast.Key(),
				},
			)))
			Expect(repicks).To(Equal([]calculation.Repick{{
				Output: out.Key(),
				From:   live.Key(),
				To:     new(fast.Key()),
			}}))
		})

		It("Should mark a re-pick to no primary when the expression reads no channel",
			func(ctx SpecContext) {
				live := createVirtual(ctx, "live")
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return live",
				}
				Expect(create(ctx, &c)).To(Succeed())
				_, repicks := apply(ctx, c.Key, setExpression("return 1.0"))
				Expect(retrieve(ctx, out.Key())[0].Primary).To(BeNil())
				Expect(repicks).To(Equal([]calculation.Repick{{
					Output: out.Key(),
					From:   live.Key(),
				}}))
			})

		It("Should mark no re-pick when the save names the new primary", func(
			ctx SpecContext,
		) {
			fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			slow := stored(ctx, "slow", every(start, telem.Second, 17))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{Output: out.Key(), Expression: "return fast"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(c.Primary).To(Equal(new(fast.Key())))
			_, repicks := apply(
				ctx,
				c.Key,
				setExpression("return slow * 2"),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary"},
					Value: new(slow.Key()),
				}),
			)
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(slow.Key())))
			Expect(repicks).To(BeEmpty())
		})

		DescribeTable("Should refuse a save that sets the stored primary",
			func(ctx SpecContext, expression, primary, next, message string) {
				inputs := map[string]channel.Channel{
					"live": createVirtual(ctx, "live"),
					"fast": stored(
						ctx,
						"fast",
						every(start, 100*telem.Millisecond, 17),
					),
					"slow": stored(ctx, "slow", every(start, telem.Second, 17)),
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
				Expect(MustBeOk(errors.AsType[validate.PathError](err)).Path).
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

		It("Should mark no re-pick for the first primary of a calculation", func(
			ctx SpecContext,
		) {
			live := createVirtual(ctx, "live")
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{Output: out.Key(), Expression: "return 1.0"}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(c.Primary).To(BeNil())
			computed, repicks := apply(ctx, c.Key, setExpression("return live"))
			Expect(computed).To(ContainElement(calculation.NewSetAction(
				calculation.SetPayload{
					Path:  []string{"primary"},
					Value: live.Key(),
				},
			)))
			Expect(repicks).To(BeEmpty())
		})

		Describe("Primary mode", func() {
			// primaryNamedAction returns the action that sets the stored flag of a
			// named primary to named.
			primaryNamedAction := func(named bool) calculation.Action {
				return calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary_named"},
					Value: named,
				})
			}
			// createNamed creates a calculation of "return fast + slow" with the
			// primary slow, and returns it with the slow and fast inputs.
			createNamed := func(ctx SpecContext) (
				calculation.Calculation,
				channel.Channel,
				channel.Channel,
			) {
				GinkgoHelper()
				slow := stored(ctx, "slow", every(start, telem.Second, 17))
				fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return fast + slow",
					Primary:    new(slow.Key()),
				}
				Expect(create(ctx, &c)).To(Succeed())
				return c, slow, fast
			}

			It("Should pick again on each save of an automatic calculation", func(
				ctx SpecContext,
			) {
				stored(ctx, "slow", every(start, telem.Second, 17))
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return slow",
				}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(c.PrimaryNamed).To(BeFalse())
				fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				computed, _ := apply(ctx, c.Key, setExpression("return slow + fast"))
				saved := retrieve(ctx, out.Key())[0]
				Expect(saved.Primary).To(Equal(new(fast.Key())))
				Expect(saved.PrimaryNamed).To(BeFalse())
				Expect(computed).To(ContainElement(calculation.NewSetAction(
					calculation.SetPayload{
						Path:  []string{"primary"},
						Value: fast.Key(),
					},
				)))
			})

			It("Should keep a named primary on a save that adds a faster input", func(
				ctx SpecContext,
			) {
				slow := stored(ctx, "slow", every(start, telem.Second, 17))
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return slow",
					Primary:    new(slow.Key()),
				}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(c.PrimaryNamed).To(BeTrue())
				stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				apply(ctx, c.Key, setExpression("return slow + fast"))
				saved := retrieve(ctx, out.Key())[0]
				Expect(saved.Primary).To(Equal(new(slow.Key())))
				Expect(saved.PrimaryNamed).To(BeTrue())
			})

			It("Should mark the primary that a set names", func(ctx SpecContext) {
				slow := stored(ctx, "slow", every(start, telem.Second, 17))
				fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return fast + slow",
				}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(c.Primary).To(Equal(new(fast.Key())))
				computed, _ := apply(ctx, c.Key, calculation.NewSetAction(
					calculation.SetPayload{
						Path:  []string{"primary"},
						Value: new(slow.Key()),
					},
				))
				saved := retrieve(ctx, out.Key())[0]
				Expect(saved.Primary).To(Equal(new(slow.Key())))
				Expect(saved.PrimaryNamed).To(BeTrue())
				Expect(computed).To(ContainElement(primaryNamedAction(true)))
			})

			It("Should make a calculation automatic when a remove clears its primary",
				func(ctx SpecContext) {
					c, _, fast := createNamed(ctx)
					Expect(c.PrimaryNamed).To(BeTrue())
					computed, repicks := apply(
						ctx,
						c.Key,
						calculation.NewRemoveAction(
							calculation.RemovePayload{Key: "primary"},
						),
					)
					saved := retrieve(ctx, c.Output)[0]
					Expect(saved.Primary).To(Equal(new(fast.Key())))
					Expect(saved.PrimaryNamed).To(BeFalse())
					Expect(computed).To(ContainElements(
						primaryNamedAction(false),
						calculation.NewSetAction(calculation.SetPayload{
							Path:  []string{"primary"},
							Value: fast.Key(),
						}),
					))
					Expect(repicks).To(BeEmpty())
				})

			It("Should make a calculation automatic when a set clears its primary",
				func(ctx SpecContext) {
					c, _, fast := createNamed(ctx)
					Expect(c.PrimaryNamed).To(BeTrue())
					apply(ctx, c.Key, calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"primary"},
						Value: nil,
					}))
					saved := retrieve(ctx, c.Output)[0]
					Expect(saved.Primary).To(Equal(new(fast.Key())))
					Expect(saved.PrimaryNamed).To(BeFalse())
				})

			It("Should make a named primary automatic when the expression stops "+
				"reading it", func(ctx SpecContext) {
				c, slow, fast := createNamed(ctx)
				computed, repicks := apply(ctx, c.Key, setExpression("return fast * 2"))
				saved := retrieve(ctx, c.Output)[0]
				Expect(saved.Primary).To(Equal(new(fast.Key())))
				Expect(saved.PrimaryNamed).To(BeFalse())
				Expect(computed).To(ContainElement(primaryNamedAction(false)))
				Expect(repicks).To(Equal([]calculation.Repick{{
					Output: c.Output,
					From:   slow.Key(),
					To:     new(fast.Key()),
				}}))
			})

			It("Should keep the flag that a client sends out of a create", func(
				ctx SpecContext,
			) {
				stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:       out.Key(),
					Expression:   "return fast",
					PrimaryNamed: true,
				}
				Expect(create(ctx, &c)).To(Succeed())
				Expect(retrieve(ctx, out.Key())[0].PrimaryNamed).To(BeFalse())
			})

			It("Should refuse an action that sets the flag", func(ctx SpecContext) {
				c, _, _ := createNamed(ctx)
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).
						Apply(ctx, c.Key, primaryNamedAction(false))
					return err
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("primary_named")),
				))
				Expect(retrieve(ctx, c.Output)[0].PrimaryNamed).To(BeTrue())
			})

			It("Should mark the primary that the upgrade picks as automatic", func(
				ctx SpecContext,
			) {
				fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				out := createVirtual(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return fast",
				}
				Expect(create(ctx, &c)).To(Succeed())
				clearPrimary(ctx, c.Key)
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:         node.DB,
					Namespace:  "primary_mode_spec",
					Migrations: []gorp.Migration{svc.PrimaryMigration()},
				})).To(Succeed())
				upgraded := retrieve(ctx, out.Key())[0]
				Expect(upgraded.Primary).To(Equal(new(fast.Key())))
				Expect(upgraded.PrimaryNamed).To(BeFalse())
			})

			It("Should build each record of the start migration as automatic", func(
				ctx SpecContext,
			) {
				fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
				out := createVirtual(ctx, "out")
				staged := MustSucceed(json.Marshal(channelv2.StagedCalculation{
					Expression: "return fast",
				}))
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return tx.Set(
						ctx,
						[]byte(channelv2.CalculationKVPrefix+out.Key().String()),
						staged,
					)
				})).To(Succeed())
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:        node.DB,
					Namespace: "primary_mode_start_spec",
					Migrations: []gorp.Migration{
						svc.Migration(statuses, func(channel.Key) bool { return true }),
						svc.PrimaryMigration(),
					},
				})).To(Succeed())
				upgraded := retrieve(ctx, out.Key())[0]
				Expect(upgraded.Primary).To(Equal(new(fast.Key())))
				Expect(upgraded.PrimaryNamed).To(BeFalse())
			})

			It(
				"Should make a named primary automatic when it loses its clock beside a "+
					"read with one",
				func(ctx SpecContext) {
					createVirtual(ctx, "live")
					stored(ctx, "source", every(start, telem.Second, 17))
					timed := stored(ctx, "timed", every(start, telem.Second, 17))
					inner := calculated(ctx, "inner", "return source * 2")
					out := createVirtual(ctx, "out")
					c := calculation.Calculation{
						Output:     out.Key(),
						Expression: "return inner + timed",
						Primary:    new(inner.Key()),
					}
					Expect(create(ctx, &c)).To(Succeed())
					apply(ctx, retrieve(ctx, inner.Key())[0].Key, setExpression(
						"return live * 2",
					))
					Expect(retrieve(ctx, out.Key())[0].PrimaryNamed).To(BeTrue())
					computed, _ := apply(
						ctx,
						c.Key,
						setExpression("return inner + timed"),
					)
					saved := retrieve(ctx, out.Key())[0]
					Expect(saved.Primary).To(Equal(new(timed.Key())))
					Expect(saved.PrimaryNamed).To(BeFalse())
					Expect(computed).To(ContainElement(primaryNamedAction(false)))
				},
			)

			Describe("EditText", func() {
				editText := func(ctx SpecContext, c calculation.Calculation, to string) {
					GinkgoHelper()
					Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).EditText(ctx, c.Key, []text.Edit{{
							Start: 0,
							End:   len([]rune(c.Expression)),
							Text:  to,
						}})
					})).To(Succeed())
				}

				It("Should keep a named primary that the new text still reads", func(
					ctx SpecContext,
				) {
					c, slow, _ := createNamed(ctx)
					editText(ctx, c, "return fast + slow * 2")
					saved := retrieve(ctx, c.Output)[0]
					Expect(saved.Primary).To(Equal(new(slow.Key())))
					Expect(saved.PrimaryNamed).To(BeTrue())
				})

				It("Should make a named primary automatic when the new text stops "+
					"reading it", func(ctx SpecContext) {
					c, _, fast := createNamed(ctx)
					editText(ctx, c, "return fast * 2")
					saved := retrieve(ctx, c.Output)[0]
					Expect(saved.Primary).To(Equal(new(fast.Key())))
					Expect(saved.PrimaryNamed).To(BeFalse())
				})

				It("Should pick a clearly faster input for an automatic primary", func(
					ctx SpecContext,
				) {
					slow := stored(ctx, "slow", every(start, telem.Second, 17))
					out := createVirtual(ctx, "out")
					c := calculation.Calculation{
						Output:     out.Key(),
						Expression: "return slow",
					}
					Expect(create(ctx, &c)).To(Succeed())
					Expect(c.Primary).To(Equal(new(slow.Key())))
					fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
					editText(ctx, c, "return slow + fast")
					saved := retrieve(ctx, out.Key())[0]
					Expect(saved.Primary).To(Equal(new(fast.Key())))
					Expect(saved.PrimaryNamed).To(BeFalse())
				})
			})

			Describe("Automatic primary on repeated saves", func() {
				// createAutomatic creates an automatic calculation of expression and
				// returns it.
				createAutomatic := func(
					ctx SpecContext,
					expression string,
				) calculation.Calculation {
					GinkgoHelper()
					out := createVirtual(ctx, "out")
					c := calculation.Calculation{
						Output:     out.Key(),
						Expression: expression,
					}
					Expect(create(ctx, &c)).To(Succeed())
					return c
				}
				// restart writes stamp to the index of ch with a new writer, so the
				// newest stretch of ch holds 1 sample.
				restart := func(
					ctx SpecContext,
					ch channel.Channel,
					stamp telem.TimeStamp,
				) {
					GinkgoHelper()
					w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
						Keys:           channel.Keys{ch.Index()},
						Start:          stamp,
						Sync:           new(true),
						ControlSubject: control.Subject{Name: "primary_restart"},
					}))
					Expect(w.Write(frame.NewUnary(
						ch.Index(),
						telem.NewSeriesV(stamp),
					))).To(BeTrue())
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}

				It("Should keep the primary when the text puts an input of the same "+
					"rate first", func(ctx SpecContext) {
					a := stored(ctx, "a", every(start, telem.Second, 17))
					stored(ctx, "b", every(start, telem.Second, 17))
					c := createAutomatic(ctx, "return a + b")
					Expect(c.Primary).To(Equal(new(a.Key())))
					for range 3 {
						_, repicks := apply(ctx, c.Key, setExpression("return b + a"))
						Expect(repicks).To(BeEmpty())
						Expect(retrieve(ctx, c.Output)[0].Primary).
							To(Equal(new(a.Key())))
						apply(ctx, c.Key, setExpression("return a + b"))
					}
				})

				It("Should keep the primary beside an input whose interval is shorter "+
					"by a tenth or less", func(ctx SpecContext) {
					kept := stored(ctx, "kept", every(start, 100*telem.Millisecond, 17))
					c := createAutomatic(ctx, "return kept")
					stored(ctx, "near", every(start, 91*telem.Millisecond, 17))
					_, repicks := apply(ctx, c.Key, setExpression("return kept + near"))
					Expect(repicks).To(BeEmpty())
					Expect(retrieve(ctx, c.Output)[0].Primary).
						To(Equal(new(kept.Key())))
				})

				It(
					"Should pick an input whose interval is shorter by more than a tenth",
					func(ctx SpecContext) {
						kept := stored(
							ctx,
							"kept",
							every(start, 100*telem.Millisecond, 17),
						)
						c := createAutomatic(ctx, "return kept")
						faster := stored(
							ctx,
							"faster",
							every(start, 89*telem.Millisecond, 17),
						)
						_, repicks := apply(
							ctx,
							c.Key,
							setExpression("return kept + faster"),
						)
						Expect(retrieve(ctx, c.Output)[0].Primary).
							To(Equal(new(faster.Key())))
						Expect(repicks).To(Equal([]calculation.Repick{{
							Output: c.Output,
							From:   kept.Key(),
							To:     new(faster.Key()),
						}}))
					},
				)

				It("Should keep the primary when its newest stretch holds 1 sample",
					func(ctx SpecContext) {
						fast := stored(
							ctx,
							"fast",
							every(start, 100*telem.Millisecond, 17),
						)
						stored(ctx, "slow", every(start, telem.Second, 17))
						c := createAutomatic(ctx, "return fast + slow")
						Expect(c.Primary).To(Equal(new(fast.Key())))
						restart(ctx, fast, start.Add(60*telem.Second))
						_, repicks := apply(
							ctx,
							c.Key,
							setExpression("return slow + fast"),
						)
						Expect(repicks).To(BeEmpty())
						Expect(retrieve(ctx, c.Output)[0].Primary).
							To(Equal(new(fast.Key())))
					})

				It("Should pick a clearly faster input beside a primary whose every "+
					"stretch holds 1 sample", func(ctx SpecContext) {
					stretches := make([][]telem.TimeStamp, 5)
					for i := range stretches {
						stretches[i] = []telem.TimeStamp{
							start.Add(telem.TimeSpan(i) * telem.Second),
						}
					}
					manual := stored(ctx, "manual", stretches...)
					c := createAutomatic(ctx, "return manual")
					Expect(c.Primary).To(Equal(new(manual.Key())))
					fast := stored(ctx, "fast", every(start, 10*telem.Millisecond, 17))
					apply(ctx, c.Key, setExpression("return manual + fast"))
					Expect(retrieve(ctx, c.Output)[0].Primary).
						To(Equal(new(fast.Key())))
				})

				It("Should replace a primary with no stored samples by an input with "+
					"a rate", func(ctx SpecContext) {
					empty := stored(ctx, "empty")
					c := createAutomatic(ctx, "return empty")
					Expect(c.Primary).To(Equal(new(empty.Key())))
					fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
					apply(ctx, c.Key, setExpression("return empty + fast"))
					Expect(retrieve(ctx, c.Output)[0].Primary).
						To(Equal(new(fast.Key())))
				})
			})
		})

		It("Should keep a named primary in the migration", func(ctx SpecContext) {
			slow := stored(ctx, "slow", every(start, telem.Second, 17))
			stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return fast + slow",
				Primary:    new(slow.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         node.DB,
				Namespace:  "primary_spec",
				Migrations: []gorp.Migration{svc.PrimaryMigration()},
			})).To(Succeed())
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(slow.Key())))
		})

		DescribeTable("Should refuse a save whose context ended with the error of the "+
			"context", func(
			ctx SpecContext,
			end func(context.Context) (context.Context, context.CancelFunc),
			expected error,
		) {
			stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			out := createVirtual(ctx, "out")
			ended, cancel := end(ctx)
			cancel()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ended, &calculation.Calculation{
					Output:     out.Key(),
					Expression: "return fast",
				})
			})).To(MatchError(expected))
			Expect(retrieve(ctx, out.Key())).To(BeEmpty())
			Expect(handled).To(BeEmpty())
		},
			Entry("when it was cancelled", context.WithCancel, context.Canceled),
			Entry("when its deadline passed", func(
				ctx context.Context,
			) (context.Context, context.CancelFunc) {
				return context.WithDeadline(ctx, time.Now())
			}, context.DeadlineExceeded),
		)

		It("Should stop the upgrade with the error of its context, changing no "+
			"calculation", func(ctx SpecContext) {
			stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{Output: out.Key(), Expression: "return fast"}
			Expect(create(ctx, &c)).To(Succeed())
			clearPrimary(ctx, c.Key)
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.PrimaryMigration().Run(ended, tx, alamos.Instrumentation{})
			})).To(MatchError(context.Canceled))
			Expect(retrieve(ctx, out.Key())[0].Primary).To(BeNil())
			Expect(handled).To(BeEmpty())
		})

		It("Should make no Repick when the upgrade picks a primary", func(
			ctx SpecContext,
		) {
			fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{Output: out.Key(), Expression: "return fast"}
			Expect(create(ctx, &c)).To(Succeed())
			clearPrimary(ctx, c.Key)
			var (
				mu      sync.Mutex
				repicks []calculation.Repick
			)
			disconnect := node.DB.Observe().OnChange(
				func(_ context.Context, cm gorp.Commit) {
					mu.Lock()
					defer mu.Unlock()
					repicks = append(repicks, svc.Repicks(cm)...)
				},
			)
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         node.DB,
				Namespace:  "primary_repick_spec",
				Migrations: []gorp.Migration{svc.PrimaryMigration()},
			})).To(Succeed())
			disconnect()
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(fast.Key())))
			mu.Lock()
			defer mu.Unlock()
			Expect(repicks).To(BeEmpty())
		})

		It("Should keep a named primary that the new text still reads", func(
			ctx SpecContext,
		) {
			fast := stored(ctx, "fast", every(start, 100*telem.Millisecond, 17))
			out := createVirtual(ctx, "out")
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return fast",
				Primary:    new(fast.Key()),
			}
			Expect(create(ctx, &c)).To(Succeed())
			stored(ctx, "faster", every(start, 10*telem.Millisecond, 17))
			var computed []calculation.Action
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				computed, err = svc.NewWriter(tx).Apply(
					ctx,
					c.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: "return faster + fast",
					}),
				)
				return err
			})).To(Succeed())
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
			read, other := createVirtual(ctx, "read"), createVirtual(ctx, "other")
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
			Expect(retrieve(ctx, out.Key())[0].Primary).To(Equal(new(read.Key())))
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
				edit := func(allowed func(resource.ID) bool) error {
					return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := svc.NewWriter(tx).
							WithAllowed(allowed).
							Apply(ctx, first.Key, calculation.NewSetExpressionAction(calculation.SetExpressionPayload{Expression: "return second * 2"}))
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
