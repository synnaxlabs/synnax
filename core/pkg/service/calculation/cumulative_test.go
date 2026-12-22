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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = DescribeTable("Accumulates",
	func(variant calculation.OperationVariant, expected bool) {
		op := calculation.Operation{Variant: variant}
		Expect(calculation.Accumulates(op)).To(Equal(expected))
	},
	Entry("a minimum with no window", calculation.MinOperation{}, true),
	Entry("a maximum with no window", calculation.MaxOperation{}, true),
	Entry("an average with no window", calculation.AvgOperation{}, true),
	Entry("an average with a window of zero", calculation.AvgOperation{
		Window: calculation.Window{Duration: new(telem.TimeSpan(0))},
	}, true),
	Entry("an average with only a reset", calculation.AvgOperation{
		Window: calculation.Window{Reset: new(channel.Key(1))},
	}, true),
	Entry("an average with a window", calculation.AvgOperation{
		Window: calculation.Window{Duration: new(telem.Second)},
	}, false),
	Entry("a derivative", calculation.DerivativeOperation{}, false),
)

var _ = Describe("Cumulative", func() {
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
	// isCumulative returns whether Cumulative returns ch, and expects no other channel.
	isCumulative := func(ctx SpecContext, ch channel.Channel) bool {
		GinkgoHelper()
		got := MustSucceed(svc.Cumulative(ctx, db, channel.Keys{ch.Key()}))
		Expect(got.IsSubsetOf(set.New(ch.Key()))).To(BeTrue())
		return got.Contains(ch.Key())
	}
	window := func(duration *telem.TimeSpan) calculation.Window {
		return calculation.Window{Duration: duration}
	}

	DescribeTable("Should tell an operation that keeps every sample",
		func(ctx SpecContext, want bool, variant calculation.OperationVariant) {
			base := create(ctx, telem.Float64T)
			calc := calculate(
				ctx,
				"return "+base.Name,
				calculation.Operation{Variant: variant},
			)
			Expect(isCumulative(ctx, calc)).To(Equal(want))
		},
		Entry("a min", true, calculation.MinOperation{}),
		Entry("a max", true, calculation.MaxOperation{}),
		Entry("an average", true, calculation.AvgOperation{}),
		Entry("a min with a duration", false, calculation.MinOperation{
			Window: window(new(telem.Second)),
		}),
		Entry("a max with a duration", false, calculation.MaxOperation{
			Window: window(new(telem.Second)),
		}),
		Entry("an average with a duration", false, calculation.AvgOperation{
			Window: window(new(telem.Second)),
		}),
		Entry("a derivative", false, calculation.DerivativeOperation{}),
	)

	DescribeTable("Should ignore the reset channel of an operation",
		func(ctx SpecContext, duration *telem.TimeSpan, want bool) {
			base, reset := create(ctx, telem.Float64T), create(ctx, telem.BooleanT)
			w := window(duration)
			w.Reset = new(reset.Key())
			calc := calculate(ctx, "return "+base.Name, calculation.Operation{
				Variant: calculation.MaxOperation{Window: w},
			})
			Expect(isCumulative(ctx, calc)).To(Equal(want))
		},
		Entry("with no duration", nil, true),
		Entry("with a duration", new(telem.Second), false),
	)

	DescribeTable("Should tell an expression that keeps a value",
		func(ctx SpecContext, format string, want bool) {
			base := create(ctx, telem.Float64T)
			calc := calculate(ctx, strings.ReplaceAll(format, "$base", base.Name))
			Expect(isCumulative(ctx, calc)).To(Equal(want))
		},
		Entry(
			"in a stateful variable",
			"total f64 $= 0\ntotal = total + $base\nreturn total",
			true,
		),
		Entry(
			"in a stateful variable of a block",
			"if $base > 0 {\n\tn f64 $= 0\n\tn = n + 1\n\treturn n\n}\nreturn $base",
			true,
		),
		Entry("in no variable", "return $base * 2", false),
		Entry("in a local variable", "twice := $base * 2\nreturn twice", false),
	)

	It("Should tell a calculation that reads one two levels down", func(
		ctx SpecContext,
	) {
		base := create(ctx, telem.Float64T)
		highest := calculate(ctx, "return "+base.Name, calculation.Operation{
			Variant: calculation.MaxOperation{},
		})
		doubled := calculate(ctx, "return "+highest.Name+" * 2")
		top := calculate(ctx, "return "+base.Name+" + "+doubled.Name)
		Expect(isCumulative(ctx, top)).To(BeTrue())
	})

	It("Should return only the given channels that are cumulative", func(
		ctx SpecContext,
	) {
		base := create(ctx, telem.Float64T)
		highest := calculate(ctx, "return "+base.Name, calculation.Operation{
			Variant: calculation.MaxOperation{},
		})
		reader := calculate(ctx, "return "+highest.Name+" * 2")
		plain := calculate(ctx, "return "+base.Name+" * 2")
		Expect(MustSucceed(svc.Cumulative(
			ctx,
			db,
			channel.Keys{base.Key(), reader.Key(), plain.Key()},
		))).To(Equal(set.New(reader.Key())))
		Expect(MustSucceed(svc.Cumulative(ctx, db, nil))).To(BeEmpty())
	})
})
