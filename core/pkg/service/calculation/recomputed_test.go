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
				reset.Key(): tr, reader.Key(): tr,
			}))
		},
	)

	It("Should span the ranges of each channel that a calculation reads", func(
		ctx SpecContext,
	) {
		a, b := create(ctx, telem.Float64T), create(ctx, telem.Float64T)
		first := calculate(ctx, "return "+a.Name+" * 2")
		both := calculate(ctx, "return "+first.Name+" + "+b.Name)
		reader := calculate(ctx, "return "+both.Name+" + 1")
		trA := (2 * telem.SecondTS).Range(3 * telem.SecondTS)
		trB := (7 * telem.SecondTS).Range(9 * telem.SecondTS)
		Expect(svc.Dependents(ctx, db, map[channel.Key]telem.TimeRange{
			a.Key(): trA, b.Key(): trB,
		})).To(Equal(map[channel.Key]telem.TimeRange{
			first.Key():  trA,
			both.Key():   trA.Union(trB),
			reader.Key(): trA.Union(trB),
		}))
	})

	It("Should reach the end of each window that a change is in", func(
		ctx SpecContext,
	) {
		base := create(ctx, telem.Float64T)
		windowed := func(input channel.Channel, d telem.TimeSpan) channel.Channel {
			GinkgoHelper()
			return calculate(ctx, "return "+input.Name, calculation.Operation{
				Variant: calculation.MaxOperation{
					Window: calculation.Window{Duration: &d},
				},
			})
		}
		short := windowed(base, 10*telem.Second)
		long := windowed(short, telem.Minute)
		at := func(end telem.TimeStamp) telem.TimeRange {
			return (12 * telem.SecondTS).Range(end * telem.SecondTS)
		}
		dependents := func(tr telem.TimeRange) map[channel.Key]telem.TimeRange {
			GinkgoHelper()
			return MustSucceed(svc.Dependents(
				ctx, db, map[channel.Key]telem.TimeRange{base.Key(): tr},
			))
		}
		Expect(dependents(at(13))).To(Equal(map[channel.Key]telem.TimeRange{
			short.Key(): at(20), long.Key(): at(60),
		}))
		Expect(dependents(telem.TimeRangeMax)).To(Equal(
			map[channel.Key]telem.TimeRange{
				short.Key(): telem.TimeRangeMax, long.Key(): telem.TimeRangeMax,
			},
		))
	})
})
