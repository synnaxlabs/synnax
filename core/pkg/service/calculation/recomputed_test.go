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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Recomputed", func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		channels = openChannels(ctx, node)
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channels,
			Framer:  node.Framer,
		}))
	})
	// create creates a channel with no calculation.
	create := func(ctx SpecContext, dataType telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: dataType,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// calculate creates the output of a calculation of expression and ops.
	calculate := func(
		ctx SpecContext,
		expression string,
		ops ...calculation.Operation,
	) channel.Channel {
		GinkgoHelper()
		var out channel.Channel
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			c := calculation.Calculation{Expression: expression, Operations: ops}
			created, err := svc.NewWriter(tx).
				CreateOutput(ctx, &c, channel.Channel{Name: UniqueChannelName()})
			if err == nil {
				out = created[0]
			}
			return err
		})).To(Succeed())
		return out
	}
	recordOf := func(ctx SpecContext, output channel.Channel) calculation.Calculation {
		GinkgoHelper()
		return MustSucceed(svc.Outputs(ctx, db, output.Key()))[output.Key()]
	}
	// recomputed returns what Recomputed tells of the commit of f.
	recomputed := func(
		ctx SpecContext, f func(w calculation.Writer) error,
	) (keys []channel.Key) {
		GinkgoHelper()
		stop := db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
			keys = append(keys, svc.Recomputed(c)...)
		})
		defer stop()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return f(svc.NewWriter(tx))
		})).To(Succeed())
		return keys
	}
	setExpression := func(expression string) calculation.Action {
		return calculation.NewSetExpressionAction(
			calculation.SetExpressionPayload{Expression: expression},
		)
	}

	It("Should tell a create, a new expression, and a delete", func(ctx SpecContext) {
		base := create(ctx, telem.Float64T)
		c := calculation.Calculation{Expression: "return " + base.Name}
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			_, err := w.CreateOutput(
				ctx, &c, channel.Channel{Name: UniqueChannelName()},
			)
			return err
		})).To(ConsistOf(c.Output))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			_, err := w.Apply(ctx, c.Key, setExpression("return "+base.Name+" * 2"))
			return err
		})).To(ConsistOf(c.Output))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			return w.Delete(ctx, c.Key)
		})).To(ConsistOf(c.Output))
	})

	It("Should tell nothing of an edit that changes no field", func(ctx SpecContext) {
		base := create(ctx, telem.Float64T)
		c := recordOf(ctx, calculate(ctx, "return "+base.Name))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			_, err := w.Apply(ctx, c.Key, setExpression(c.Expression))
			return err
		})).To(BeEmpty())
	})

	It("Should tell new reads", func(ctx SpecContext) {
		base, other := create(ctx, telem.Float64T), create(ctx, telem.Float64T)
		c := recordOf(ctx, calculate(ctx, "return "+base.Name))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			return w.SetReads(ctx, c, []channel.Key{other.Key()})
		})).To(ConsistOf(c.Output))
	})

	It("Should tell a text edit only when it changes the reads", func(ctx SpecContext) {
		base, other := create(ctx, telem.Float64T), create(ctx, telem.Float64T)
		c := recordOf(ctx, calculate(ctx, "return "+base.Name))
		edit := func(e text.Edit) []channel.Key {
			GinkgoHelper()
			return recomputed(ctx, func(w calculation.Writer) error {
				return w.EditText(ctx, c.Key, []text.Edit{e})
			})
		}
		Expect(edit(text.Edit{Text: " "})).To(BeEmpty())
		Expect(edit(text.Edit{
			Start: 8, End: 8 + len(base.Name), Text: other.Name,
		})).To(ConsistOf(c.Output))
	})

	It("Should tell a new reset channel from a move of channels", func(
		ctx SpecContext,
	) {
		base := create(ctx, telem.Float64T)
		reset, moved := create(ctx, telem.BooleanT), create(ctx, telem.BooleanT)
		calc := calculate(ctx, "return "+base.Name, calculation.Operation{
			Variant: calculation.MaxOperation{
				Window: calculation.Window{Reset: new(reset.Key())},
			},
		})
		var keys []channel.Key
		stop := db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
			keys = append(keys, svc.Recomputed(c)...)
		})
		defer stop()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Retarget(
				ctx,
				map[channel.Key]channel.Key{reset.Key(): moved.Key()},
				func(gorp.ReferenceID) bool { return true },
			)
		})).To(Succeed())
		Expect(keys).To(ConsistOf(calc.Key()))
	})

	It("Should find the calculations that read or reset on a channel through others",
		func(ctx SpecContext) {
			base := create(ctx, telem.Float64T)
			root := calculate(ctx, "return "+base.Name+" > 1")
			reset := calculate(ctx, "return "+base.Name, calculation.Operation{
				Variant: calculation.MaxOperation{
					Window: calculation.Window{Reset: new(root.Key())},
				},
			})
			reader := calculate(ctx, "return "+reset.Name+" + 1")
			calculate(ctx, "return "+base.Name+" * 5")
			tr := (2 * telem.SecondTS).Range(3 * telem.SecondTS)
			Expect(svc.Dependents(
				ctx, db, map[channel.Key]telem.TimeRange{root.Key(): tr},
			)).To(Equal(map[channel.Key]telem.TimeRange{
				reset.Key(): telem.TimeRangeMax, reader.Key(): telem.TimeRangeMax,
			}))
		},
	)

	Describe("Ranges of dependents", func() {
		var (
			base, other channel.Channel
			tr          = (72 * telem.SecondTS).Range(73 * telem.SecondTS)
		)
		// between returns the range from start to end, in seconds.
		between := func(start, end telem.TimeStamp) telem.TimeRange {
			return (start * telem.SecondTS).Range(end * telem.SecondTS)
		}
		window := func(d telem.TimeSpan) calculation.Window {
			return calculation.Window{Duration: &d}
		}
		dependents := func(
			ctx SpecContext, changed telem.TimeRange, keys ...channel.Key,
		) map[channel.Key]telem.TimeRange {
			GinkgoHelper()
			ranges := make(map[channel.Key]telem.TimeRange)
			for _, key := range keys {
				ranges[key] = changed
			}
			return MustSucceed(svc.Dependents(ctx, db, ranges))
		}
		BeforeEach(func(ctx SpecContext) {
			base, other = create(ctx, telem.Float64T), create(ctx, telem.BooleanT)
		})

		// In each expression, IN is the changed channel. expected holds for the
		// calculation, and for one that reads it.
		DescribeTable("Should hold each output that a change can reach",
			func(
				ctx SpecContext,
				expression string,
				variants func() []calculation.OperationVariant,
				expected telem.TimeRange,
			) {
				var ops []calculation.Operation
				for _, v := range variants() {
					ops = append(ops, calculation.Operation{Variant: v})
				}
				expression = strings.NewReplacer(
					"IN", base.Name, "OTHER", other.Name,
				).Replace(expression)
				calc := calculate(ctx, expression, ops...)
				reader := calculate(ctx, "return "+calc.Name+" * 2")
				Expect(dependents(ctx, tr, base.Key())).To(Equal(
					map[channel.Key]telem.TimeRange{
						calc.Key(): expected, reader.Key(): expected,
					},
				))
			},
			Entry("no operation", "return IN * 2", noOperations, tr),
			Entry("a min with a duration", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{
						calculation.MinOperation{Window: window(10 * telem.Second)},
					}
				}, between(70, 80)),
			Entry("a max with a duration", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{
						calculation.MaxOperation{Window: window(10 * telem.Second)},
					}
				}, between(70, 80)),
			Entry("an avg with a duration", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{
						calculation.AvgOperation{Window: window(10 * telem.Second)},
					}
				}, between(70, 80)),
			Entry("a max with a duration and a reset", "return IN",
				func() []calculation.OperationVariant {
					w := window(10 * telem.Second)
					w.Reset = new(other.Key())
					return []calculation.OperationVariant{
						calculation.MaxOperation{Window: w},
					}
				}, between(70, 80)),
			Entry("two operations with a duration", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{
						calculation.MaxOperation{Window: window(10 * telem.Second)},
						calculation.AvgOperation{Window: window(telem.Minute)},
					}
				}, between(60, 120)),
			Entry("a min with no window", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{calculation.MinOperation{}}
				}, telem.TimeRangeMax),
			Entry("a max with no window", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{calculation.MaxOperation{}}
				}, telem.TimeRangeMax),
			Entry("an avg with no window", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{calculation.AvgOperation{}}
				}, telem.TimeRangeMax),
			Entry("a max with only a reset", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{calculation.MaxOperation{
						Window: calculation.Window{Reset: new(other.Key())},
					}}
				}, telem.TimeRangeMax),
			Entry("a derivative", "return IN",
				func() []calculation.OperationVariant {
					return []calculation.OperationVariant{
						calculation.DerivativeOperation{},
					}
				}, telem.TimeRangeMax),
			Entry("a stateful variable", "x $= 0.0\nx = x + IN\nreturn x",
				noOperations, telem.TimeRangeMax),
			Entry("a second channel", "if OTHER {\n\treturn IN\n}\nreturn 0.0",
				noOperations, telem.TimeRangeMax),
		)

		It("Should hold the window of a change to a reset channel", func(
			ctx SpecContext,
		) {
			w := window(10 * telem.Second)
			w.Reset = new(other.Key())
			calc := calculate(ctx, "return "+base.Name, calculation.Operation{
				Variant: calculation.MaxOperation{Window: w},
			})
			Expect(dependents(ctx, tr, other.Key())).To(Equal(
				map[channel.Key]telem.TimeRange{calc.Key(): between(70, 80)},
			))
		})

		It("Should stop at the end of time", func(ctx SpecContext) {
			calc := calculate(ctx, "return "+base.Name, calculation.Operation{
				Variant: calculation.MaxOperation{Window: window(10 * telem.Second)},
			})
			Expect(dependents(ctx, telem.TimeRangeMax, base.Key())).To(Equal(
				map[channel.Key]telem.TimeRange{calc.Key(): telem.TimeRangeMax},
			))
		})

		It("Should span the changes of each path to a calculation", func(
			ctx SpecContext,
		) {
			reset := calculate(ctx, "return "+other.Name)
			w := window(10 * telem.Second)
			w.Reset = new(reset.Key())
			calc := calculate(ctx, "return "+base.Name, calculation.Operation{
				Variant: calculation.MaxOperation{Window: w},
			})
			reader := calculate(ctx, "return "+calc.Name+" + 1")
			early := between(11, 12)
			Expect(svc.Dependents(ctx, db, map[channel.Key]telem.TimeRange{
				base.Key(): tr, other.Key(): early,
			})).To(Equal(map[channel.Key]telem.TimeRange{
				reset.Key():  early,
				calc.Key():   between(10, 80),
				reader.Key(): between(10, 80),
			}))
		})
	})
})

func noOperations() []calculation.OperationVariant { return nil }
