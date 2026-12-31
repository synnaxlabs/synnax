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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Recomputed", func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		svc      *calculation.Service
		// stored holds the stamps of the samples of each channel that stores some.
		stored map[channel.Key][]telem.TimeStamp
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		channels = openChannels(ctx, node)
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channels,
		}))
		stored = make(map[channel.Key][]telem.TimeStamp)
	})
	// stampAfter is the calculation.StampAfter of stored.
	stampAfter := func(
		_ context.Context,
		key channel.Key,
		at telem.TimeStamp,
		n int64,
	) (telem.TimeStamp, error) {
		i, _ := slices.BinarySearch(stored[key], at)
		if i += int(n) - 1; i < len(stored[key]) {
			return stored[key][i], nil
		}
		return telem.TimeStampMax, nil
	}
	// create creates a channel with no calculation.
	create := func(ctx SpecContext, dataType telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: dataType,
			Virtual:  true,
		}
		Create(ctx, db, channels, &ch)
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
				CreateOutput(ctx, &c, channel.Channel{Handle: UniqueChannelName()})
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
		c := calculation.Calculation{Expression: "return " + base.Handle}
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			_, err := w.CreateOutput(
				ctx, &c, channel.Channel{Handle: UniqueChannelName()},
			)
			return err
		})).To(ConsistOf(c.Output))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			_, err := w.Apply(ctx, c.Key, setExpression("return "+base.Handle+" * 2"))
			return err
		})).To(ConsistOf(c.Output))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			return w.Delete(ctx, c.Key)
		})).To(ConsistOf(c.Output))
	})

	It("Should tell nothing of an edit that changes no field", func(ctx SpecContext) {
		base := create(ctx, telem.Float64T)
		c := recordOf(ctx, calculate(ctx, "return "+base.Handle))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			_, err := w.Apply(ctx, c.Key, setExpression(c.Expression))
			return err
		})).To(BeEmpty())
	})

	It("Should tell new reads", func(ctx SpecContext) {
		base, other := create(ctx, telem.Float64T), create(ctx, telem.Float64T)
		c := recordOf(ctx, calculate(ctx, "return "+base.Handle))
		Expect(recomputed(ctx, func(w calculation.Writer) error {
			return w.SetReads(ctx, c, []channel.Key{other.Key()})
		})).To(ConsistOf(c.Output))
	})

	It("Should tell a text edit only when it changes the reads", func(ctx SpecContext) {
		base, other := create(ctx, telem.Float64T), create(ctx, telem.Float64T)
		c := recordOf(ctx, calculate(ctx, "return "+base.Handle))
		edit := func(e text.Edit) []channel.Key {
			GinkgoHelper()
			return recomputed(ctx, func(w calculation.Writer) error {
				return w.EditText(ctx, c.Key, []text.Edit{e})
			})
		}
		Expect(edit(text.Edit{Text: " "})).To(BeEmpty())
		Expect(edit(text.Edit{
			Start: 8, End: 8 + len(base.Handle), Text: other.Handle,
		})).To(ConsistOf(c.Output))
	})

	It("Should tell a new reset channel from a move of channels", func(
		ctx SpecContext,
	) {
		base := create(ctx, telem.Float64T)
		reset, moved := create(ctx, telem.BooleanT), create(ctx, telem.BooleanT)
		calc := calculate(ctx, "return "+base.Handle, calculation.Operation{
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
			root := calculate(ctx, "return "+base.Handle+" > 1")
			reset := calculate(ctx, "return "+base.Handle, calculation.Operation{
				Variant: calculation.MaxOperation{
					Window: calculation.Window{Reset: new(root.Key())},
				},
			})
			reader := calculate(ctx, "return "+reset.Handle+" + 1")
			calculate(ctx, "return "+base.Handle+" * 5")
			tr := (2 * telem.SecondTS).Range(3 * telem.SecondTS)
			Expect(svc.Dependents(
				ctx, db, map[channel.Key]telem.TimeRange{root.Key(): tr}, stampAfter,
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
			return MustSucceed(svc.Dependents(ctx, db, ranges, stampAfter))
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
				vs := variants()
				ops := make([]calculation.Operation, len(vs))
				for i, v := range vs {
					ops[i].Variant = v
				}
				expression = strings.NewReplacer(
					"IN", base.Handle, "OTHER", other.Handle,
				).Replace(expression)
				calc := calculate(ctx, expression, ops...)
				reader := calculate(ctx, "return "+calc.Handle+" * 2")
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
					return []calculation.OperationVariant{
						calculation.MaxOperation{Reset: new(other.Key())},
					}
				}, telem.TimeRangeMax),
			Entry("a stateful variable", "x $= 0.0\nx = x + IN\nreturn x",
				noOperations, telem.TimeRangeMax),
		)

		It("Should hold the window of a change to a reset channel", func(
			ctx SpecContext,
		) {
			w := window(10 * telem.Second)
			w.Reset = new(other.Key())
			calc := calculate(ctx, "return "+base.Handle, calculation.Operation{
				Variant: calculation.MaxOperation{Window: w},
			})
			Expect(dependents(ctx, tr, other.Key())).To(Equal(
				map[channel.Key]telem.TimeRange{calc.Key(): between(70, 80)},
			))
		})

		It("Should stop at the end of time", func(ctx SpecContext) {
			calc := calculate(ctx, "return "+base.Handle, calculation.Operation{
				Variant: calculation.MaxOperation{Window: window(10 * telem.Second)},
			})
			Expect(dependents(ctx, telem.TimeRangeMax, base.Key())).To(Equal(
				map[channel.Key]telem.TimeRange{calc.Key(): telem.TimeRangeMax},
			))
		})

		It("Should span the changes of each path to a calculation", func(
			ctx SpecContext,
		) {
			reset := calculate(ctx, "return "+other.Handle)
			w := window(10 * telem.Second)
			w.Reset = new(reset.Key())
			calc := calculate(ctx, "return "+base.Handle, calculation.Operation{
				Variant: calculation.MaxOperation{Window: w},
			})
			reader := calculate(ctx, "return "+calc.Handle+" + 1")
			early := between(11, 12)
			Expect(svc.Dependents(ctx, db, map[channel.Key]telem.TimeRange{
				base.Key(): tr, other.Key(): early,
			}, stampAfter)).To(Equal(map[channel.Key]telem.TimeRange{
				reset.Key():  early,
				calc.Key():   between(10, 80),
				reader.Key(): between(10, 80),
			}))
		})

		Describe("Of a held sample", func() {
			var a, b channel.Channel
			// store creates a channel with a sample at each of stamps, in seconds.
			store := func(ctx SpecContext, stamps ...telem.TimeStamp) channel.Channel {
				GinkgoHelper()
				ch := create(ctx, telem.Float64T)
				for _, stamp := range stamps {
					stored[ch.Key()] = append(stored[ch.Key()], stamp*telem.SecondTS)
				}
				return ch
			}
			// timedBy creates the output of a calculation of expression that primary
			// times.
			timedBy := func(
				ctx SpecContext,
				primary channel.Channel,
				expression string,
				ops ...calculation.Operation,
			) channel.Channel {
				GinkgoHelper()
				var out channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					c := calculation.Calculation{
						Expression: expression,
						Operations: ops,
						Primary:    new(primary.Key()),
					}
					created, err := svc.NewWriter(tx).
						CreateOutput(ctx, &c, channel.Channel{Handle: UniqueChannelName()})
					if err == nil {
						out = created[0]
					}
					return err
				})).To(Succeed())
				return out
			}
			derivative := calculation.Operation{
				Variant: calculation.DerivativeOperation{},
			}
			// rangeOf returns the range of the change to calc when a changes over tr.
			rangeOf := func(ctx SpecContext, calc channel.Channel) telem.TimeRange {
				GinkgoHelper()
				return dependents(ctx, tr, a.Key())[calc.Key()]
			}
			from := func(start telem.TimeStamp) telem.TimeRange {
				return start.Range(telem.TimeStampMax)
			}
			BeforeEach(func(ctx SpecContext) {
				stamps := make([]telem.TimeStamp, 21)
				stamps[0] = 72
				for i := range telem.TimeStamp(20) {
					stamps[i+1] = 80 + i
				}
				a, b = store(ctx, stamps...), store(ctx, 1, 100)
			})

			It("Should end at the next sample of an input that another one times", func(
				ctx SpecContext,
			) {
				calc := timedBy(ctx, b, "return "+a.Handle+" + "+b.Handle)
				reader := calculate(ctx, "return "+calc.Handle+" * 2")
				Expect(rangeOf(ctx, calc)).To(Equal(between(72, 80)))
				Expect(rangeOf(ctx, reader)).To(Equal(between(72, 80)))
			})

			It("Should not grow for the input that times the output", func(
				ctx SpecContext,
			) {
				calc := timedBy(ctx, a, "return "+a.Handle+" + "+b.Handle)
				Expect(rangeOf(ctx, calc)).To(Equal(tr))
			})

			It("Should hold each stamp at which a join can pick another lead", func(
				ctx SpecContext,
			) {
				calc := calculate(ctx, "return "+a.Handle+" + "+b.Handle)
				Expect(rangeOf(ctx, calc)).To(Equal(telem.TimeRange{
					Start: tr.Start.Add(-join.Stop), End: 96 * telem.SecondTS,
				}))
			})

			It("Should have no end with too few later samples", func(
				ctx SpecContext,
			) {
				calc := timedBy(ctx, a, "return "+a.Handle+" + "+b.Handle)
				late := (101 * telem.SecondTS).Range(102 * telem.SecondTS)
				Expect(dependents(ctx, late, b.Key())[calc.Key()]).
					To(Equal(from(late.Start)))
				auto := calculate(ctx, "return "+a.Handle+" + "+b.Handle)
				Expect(dependents(ctx, between(85, 86), a.Key())[auto.Key()]).
					To(Equal(from((85 * telem.SecondTS).Add(-join.Stop))))
			})

			It("Should hold the next output of a derivative", func(ctx SpecContext) {
				calc := calculate(ctx, "return "+a.Handle, derivative)
				Expect(rangeOf(ctx, calc)).To(Equal(
					tr.Start.Range(80*telem.SecondTS + 1),
				))
				joined := timedBy(ctx, a, "return "+a.Handle+" + "+b.Handle, derivative)
				Expect(rangeOf(ctx, joined)).To(Equal(from(tr.Start)))
			})

			It("Should follow a held calculation of one input to its samples", func(
				ctx SpecContext,
			) {
				double := calculate(ctx, "return "+a.Handle+" * 2")
				calc := timedBy(ctx, b, "return "+double.Handle+" + "+b.Handle)
				Expect(rangeOf(ctx, calc)).To(Equal(between(72, 80)))
			})

			It("Should have no end for another held calculation", func(
				ctx SpecContext,
			) {
				peak := calculate(ctx, "return "+a.Handle, calculation.Operation{
					Variant: calculation.MaxOperation{
						Window: window(10 * telem.Second),
					},
				})
				calc := timedBy(ctx, b, "return "+peak.Handle+" + "+b.Handle)
				Expect(rangeOf(ctx, calc)).To(Equal(from(70 * telem.SecondTS)))
			})

			It("Should have no end for a change with no end", func(ctx SpecContext) {
				calc := timedBy(ctx, b, "return "+a.Handle+" + "+b.Handle)
				Expect(dependents(ctx, from(tr.Start), a.Key())[calc.Key()]).
					To(Equal(from(tr.Start)))
			})

			It("Should look up each sample once", func(ctx SpecContext) {
				sum := timedBy(ctx, b, "return "+a.Handle+" + "+b.Handle)
				product := timedBy(ctx, b, "return "+a.Handle+" * "+b.Handle)
				var lookups int
				Expect(svc.Dependents(
					ctx,
					db,
					map[channel.Key]telem.TimeRange{a.Key(): tr},
					func(
						ctx context.Context,
						key channel.Key,
						at telem.TimeStamp,
						n int64,
					) (telem.TimeStamp, error) {
						lookups++
						return stampAfter(ctx, key, at, n)
					},
				)).To(Equal(map[channel.Key]telem.TimeRange{
					sum.Key(): between(72, 80), product.Key(): between(72, 80),
				}))
				Expect(lookups).To(Equal(1))
			})

			It("Should have no end after one failed lookup", func(ctx SpecContext) {
				sum := timedBy(ctx, b, "return "+a.Handle+" + "+b.Handle)
				product := timedBy(ctx, b, "return "+a.Handle+" * "+b.Handle)
				var lookups int
				Expect(svc.Dependents(
					ctx,
					db,
					map[channel.Key]telem.TimeRange{a.Key(): tr},
					func(
						context.Context, channel.Key, telem.TimeStamp, int64,
					) (telem.TimeStamp, error) {
						lookups++
						return 0, errors.New("failed lookup")
					},
				)).To(Equal(map[channel.Key]telem.TimeRange{
					sum.Key(): from(tr.Start), product.Key(): from(tr.Start),
				}))
				Expect(lookups).To(Equal(1))
			})

			It("Should return the error of a ctx that ends in a lookup", func(
				ctx SpecContext,
			) {
				timedBy(ctx, b, "return "+a.Handle+" + "+b.Handle)
				lookupCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				Expect(svc.Dependents(
					lookupCtx,
					db,
					map[channel.Key]telem.TimeRange{a.Key(): tr},
					func(
						ctx context.Context, _ channel.Key, _ telem.TimeStamp, _ int64,
					) (telem.TimeStamp, error) {
						cancel()
						return 0, ctx.Err()
					},
				)).Error().To(MatchError(context.Canceled))
			})
		})
	})
})

func noOperations() []calculation.OperationVariant { return nil }
