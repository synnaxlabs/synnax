// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// failingResolver fails every lookup with context.Canceled.
type failingResolver struct{}

func (failingResolver) Resolve(context.Context, string) (*symbol.Symbol, error) {
	return nil, context.Canceled
}

func (failingResolver) ResolveKey(context.Context, uint32) (*symbol.Symbol, error) {
	return nil, context.Canceled
}

func (failingResolver) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, context.Canceled
}

// formula is a calculation to analyze, with the channel fields of its output.
type formula struct {
	Name       string
	RawKey     channel.Key
	Expression string
	Operations []calculation.Operation
}

func (f formula) output() channel.Channel {
	return channel.Channel{
		Name:   f.Name,
		RawKey: f.RawKey,
	}
}

// Key returns the key of the output of f.
func (f formula) Key() channel.Key { return f.output().Key() }

// analyze analyzes the expression and operations of c as the calculation that writes
// its output.
func analyze(
	ctx context.Context,
	a *compiler.Analyzer,
	c formula,
) (compiler.AnalysisResult, error) {
	return a.AnalyzeExpression(
		ctx,
		c.output(),
		c.Expression,
		compiler.HasDerivative(c.Operations),
		nil,
	)
}

var _ = Describe("Modules", func() {
	It("Should read no module that a program can import", func(ctx SpecContext) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		res, err := analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "return math.inf * 2.0",
		})
		Expect(err).To(MatchError(ContainSubstring("math.inf does not exist")))
		Expect(res.Unresolved).To(ConsistOf("math.inf"))
	})
})

var _ = Describe("Kept channels", func() {
	// create stores a channel named name in the folder named place, or at the top
	// level when place is empty, and returns its key.
	create := func(ctx context.Context, place, name string) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		if place != "" {
			g := MustSucceed(groups.CreateOrRetrieve(ctx, place, resource.TypeChannel))
			ch.Group = &g.Key
		}
		channeltestutil.Create(ctx, db, channelSvc, &ch)
		return ch.Key()
	}
	// newAnalyzer returns an analyzer that reads the channels of the suite.
	newAnalyzer := func() *compiler.Analyzer {
		return compiler.NewAnalyzer(
			resolver.ForEvery(
				resolver.NewConsistent(resolver.New(channelSvc, db, nil)),
			),
			db,
		)
	}
	// keep analyzes the expression of a calculation of a with the kept channels.
	keep := func(
		ctx context.Context,
		a *compiler.Analyzer,
		expression string,
		kept ...channel.Key,
	) (compiler.AnalysisResult, error) {
		out := formula{Name: "doubled", RawKey: distchannel.NewKey(1, 9)}
		return a.AnalyzeExpression(ctx, out.output(), expression, false, nil, kept...)
	}

	DescribeTable("Should refuse a bare name of a kept channel in a folder, and "+
		"return the channel that the name read",
		func(
			ctx SpecContext,
			place string,
			expected func(name string) string,
		) {
			name := channeltestutil.UniqueChannelName()
			top := create(ctx, "", name)
			kept := create(ctx, place, name)
			a := newAnalyzer().WithChannels(channelSvc, nil)
			res, err := keep(ctx, a, "return "+name+" * 2", kept)
			Expect(err).To(MatchError(SatisfyAll(
				ContainSubstring(expected(name)),
				ContainSubstring("open it in the editor to see the channel and how "+
					"to fix it"),
				Not(ContainSubstring(place)),
			)))
			Expect(res.Deps).To(ConsistOf(top))
		},
		Entry(
			"in a folder with a space, that the name read before it moved",
			"Stand A",
			func(name string) string {
				return `"` + name + `" now reads a channel that is not in a folder, ` +
					`but it read a channel in a folder before`
			},
		),
		Entry(
			"that the name read before it moved",
			"plant",
			func(name string) string {
				return `"` + name + `" now reads a channel that is not in a folder, ` +
					`but it read a channel in a folder before`
			},
		),
	)

	DescribeTable("Should name the path of a kept channel that the reader may see",
		func(
			ctx SpecContext,
			place string,
			expected func(name string) string,
		) {
			name := channeltestutil.UniqueChannelName()
			create(ctx, "", name)
			kept := create(ctx, place, name)
			a := newAnalyzer().
				WithChannels(channelSvc, nil).
				WithAllowed(func(resource.ID) bool { return true })
			res, err := keep(ctx, a, "return "+name+" * 2", kept)
			Expect(err).To(MatchError(ContainSubstring(expected(name))))
			Expect(res.Deps).To(HaveLen(1))
		},
		Entry(
			"in a folder with a space, that the name read before it moved",
			"Stand A",
			func(name string) string {
				return `write 'Stand A.` + name + `' to read that channel`
			},
		),
		Entry(
			"that the name read before it moved",
			"plant",
			func(name string) string {
				return `"` + name + `" now reads a channel that is not in a folder, ` +
					`but it read channel "plant.` + name + `" before`
			},
		),
	)

	It("Should name no path of a kept channel in a folder that the reader may not "+
		"see", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		top := create(ctx, "", name)
		kept := create(ctx, "Stand A", name)
		a := newAnalyzer().
			WithChannels(channelSvc, nil).
			WithAllowed(func(id resource.ID) bool { return id.Type != resource.TypeGroup })
		res, err := keep(ctx, a, "return "+name+" * 2", kept)
		Expect(err).To(MatchError(SatisfyAll(
			ContainSubstring(`"`+name+`" now reads a channel that is not in a `+
				`folder, but it read a channel in a folder before`),
			Not(ContainSubstring("Stand A")),
		)))
		Expect(res.Deps).To(ConsistOf(top))
	})

	It("Should read a kept channel by its path", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		create(ctx, "", name)
		kept := create(ctx, "plant", name)
		a := newAnalyzer().WithChannels(channelSvc, nil)
		res := MustSucceed(keep(ctx, a, "return plant."+name+" * 2", kept))
		Expect(res.Deps).To(ConsistOf(kept))
	})

	It("Should refuse kept channels with no channel service", func(ctx SpecContext) {
		kept := create(ctx, "plant", channeltestutil.UniqueChannelName())
		Expect(keep(ctx, newAnalyzer(), "return 2", kept)).Error().To(MatchError(
			ContainSubstring("keeps channels with no channel service"),
		))
	})
})

var _ = Describe("Analyze", func() {
	It("Should return the error of a failed read instead of diagnostics", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(failingResolver{}), nil)
		res, err := analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "return sensor + 1",
		})
		Expect(err).To(BeIdenticalTo(context.Canceled))
		Expect(res.Unresolved).To(BeEmpty())
	})

	It("Should analyze an expression whose last line ends in a comment", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		res := MustSucceed(analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "return 1 + 1 // two",
		}))
		Expect(res.ChanDataType).To(Equal(telem.Int64T))
	})

	It("Should give a whole number in ns a whole number output", func(ctx SpecContext) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{{
			Name: "latency",
			Kind: symbol.KindChannel,
			Type: types.Chan(units.In(types.I64(), "ns")),
			ID:   1,
		}}), nil)
		res := MustSucceed(analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "return latency * 2",
		}))
		Expect(res.ChanDataType).To(Equal(telem.Int64T))
	})

	DescribeTable(
		"Should place an error at its position in the expression",
		func(ctx SpecContext, expression, message string) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
			Expect(
				analyze(ctx, a, formula{Name: "calc", Expression: expression}),
			).
				Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"for a parse error at the end of the text",
			"return 1 +",
			"1:10 error [E1000]: syntax error: the expression ends after '+'",
		),
		Entry(
			"for a parse error at the end of a second line",
			"x := 1\nreturn x +",
			"2:10 error [E1000]: syntax error: the expression ends after '+'",
		),
	)

	It("Should place an analysis error on the first line at its position", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		res, err := analyze(
			ctx,
			a,
			formula{Name: "calc", Expression: `return "a" + 1`},
		)
		Expect(err).To(MatchError(ContainSubstring("1:7 error")))
		Expect(res.Unresolved).To(BeEmpty())
	})

	It("Should reject an expression that returns no value", func(ctx SpecContext) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		res, err := analyze(ctx, a, formula{Name: "calc", Expression: "1 + 1"})
		Expect(err).To(MatchError(
			ContainSubstring(`calculated channel "calc" returns no value`),
		))
		Expect(res.Deps).To(Equal(channel.Keys{}))
		Expect(res.ChanDataType).To(BeZero())
	})

	DescribeTable("Should reject two statements on one line",
		func(ctx SpecContext, expression string, messages ...string) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
			res, err := analyze(ctx, a, formula{Name: "calc", Expression: expression})
			Expect(err).To(BeAssignableToTypeOf(&diagnostics.Diagnostics{}))
			for _, message := range messages {
				Expect(err).To(MatchError(ContainSubstring(message)))
			}
			Expect(res.ChanDataType).To(BeZero())
		},
		Entry("in an expression with no other error",
			"x := 1 y := 2\nreturn x",
			"1:7 error [E1007]: two statements on one line"),
		Entry("beside an error of the analysis",
			"x := gone y := 2\nreturn y",
			"1:10 error [E1007]: two statements on one line", "undefined symbol"),
		Entry("beside a missing value",
			"x := 1 y := 2",
			"1:7 error [E1007]: two statements on one line",
			`calculated channel "calc" returns no value`),
	)

	It("Should reject a derivative of an expression that returns no value", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		res, err := analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "1 + 1",
			Operations: []calculation.Operation{
				{Variant: calculation.DerivativeOperation{}},
			},
		})
		Expect(err).To(MatchError(ContainSubstring("returns no value")))
		Expect(res.Deps).To(Equal(channel.Keys{}))
		Expect(res.ChanDataType).To(BeZero())
	})

	Describe("Type Inference", func() {
		It(
			"Should infer the correct type for integer literal expressions",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				ch := formula{Name: "calc", Expression: "return 1 + 2"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(telem.Int64T))
			},
		)

		It(
			"Should infer the correct type for float literal expressions",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				ch := formula{Name: "calc", Expression: "return 1.0 + 2.0"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)

		It(
			"Should infer the correct type when referencing a float32 channel",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{Name: "calc", Expression: "return sensor * 2.0"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(telem.Float32T))
			},
		)

		It(
			"Should infer the correct type when referencing an int64 channel",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   10,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{Name: "calc", Expression: "return sensor + 1"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(telem.Int64T))
			},
		)

		It(
			"Should infer the correct type when referencing multiple channels",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10,
					},
					{
						Name: "b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   20,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{Name: "calc", Expression: "return a + b"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)
	})

	DescribeTable(
		"TextOrder",
		func(ctx SpecContext, expression string, order channel.Keys) {
			names := []string{"a", "b", "c"}
			r := make(StaticResolver, 0, len(names))
			for i, name := range names {
				r = append(r, symbol.Symbol{
					Name: name,
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   30 - 10*i,
				})
			}
			a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
			res := MustSucceed(analyze(ctx, a, formula{
				Name:       "calc",
				Expression: expression,
			}))
			Expect(res.TextOrder).To(Equal(order))
			Expect(res.Deps).To(ConsistOf(order))
		},
		Entry("against key order", "return a + b", channel.Keys{30, 20}),
		Entry("with key order", "return b + a", channel.Keys{20, 30}),
		Entry("for a repeated read", "return c * a + c", channel.Keys{10, 30}),
		Entry("in parentheses", "return c + b * (a - c)", channel.Keys{10, 20, 30}),
		Entry(
			"across statements",
			"x := b * 2.0\nreturn a + x",
			channel.Keys{20, 30},
		),
		Entry("for no read", "return 1 + 2", channel.Keys{}),
	)

	Describe("Deps", func() {
		It(
			"Should return no deps for a pure literal expression",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				ch := formula{Name: "calc", Expression: "return 1 + 2"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.Deps).To(BeEmpty())
			},
		)

		It(
			"Should return the key of a single referenced channel",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{Name: "calc", Expression: "return sensor * 2.0"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.Deps).To(ConsistOf(channel.Key(10)))
			},
		)

		It(
			"Should return keys for multiple referenced channels",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10,
					},
					{
						Name: "b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   20,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{Name: "calc", Expression: "return a + b"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.Deps).To(ConsistOf(channel.Key(10), channel.Key(20)))
			},
		)

		It(
			"Should not duplicate a channel referenced multiple times",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{
					Name:       "calc",
					Expression: "return sensor + sensor",
				}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.Deps).To(ConsistOf(channel.Key(10)))
			},
		)

		It(
			"Should resolve deps of a previously analyzed stored channel",
			func(ctx SpecContext) {
				first := formula{
					Name:       "first",
					Expression: "return 1.0",
					RawKey:     distchannel.NewKey(1, 5),
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{{
					Name: "first",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
					ID:   int(first.Key()),
				}}), nil)
				MustSucceed(analyze(ctx, a, first))
				second := formula{
					Name:       "second",
					Expression: "return first + 1.0",
				}
				res := MustSucceed(analyze(ctx, a, second))
				Expect(res.Deps).To(ConsistOf(first.Key()))
			},
		)

		It("Should return the keys of the channels that an expression with an "+
			"undefined name reads", func(ctx SpecContext) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   10,
			}}), nil)
			res, err := analyze(ctx, a, formula{
				Name:       "calc",
				Expression: "return sensor + missing",
			})
			Expect(err).To(MatchError(ContainSubstring("undefined symbol: missing")))
			Expect(res.Deps).To(ConsistOf(channel.Key(10)))
			Expect(res.Unresolved).To(ConsistOf("missing"))
			Expect(res.ChanDataType).To(BeZero())
		})
	})

	Describe("Channel Caching", func() {
		It(
			"Should resolve an analyzed stored channel with its analyzed type",
			func(ctx SpecContext) {
				sensor := formula{
					Name:       "sensor",
					Expression: "return 1.0",
					RawKey:     distchannel.NewKey(1, 1),
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
					ID:   int(sensor.Key()),
				}}), nil)
				MustSucceed(analyze(ctx, a, sensor))
				calc := formula{
					Name:       "calc",
					Expression: "return sensor + 1.0",
					RawKey:     distchannel.NewKey(1, 2),
				}
				res := MustSucceed(analyze(ctx, a, calc))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)

		It(
			"Should cache multiple channels and resolve a chain of dependencies",
			func(ctx SpecContext) {
				first := formula{
					Name:       "first",
					Expression: "return 1.0",
					RawKey:     distchannel.NewKey(1, 5),
				}
				second := formula{
					Name:       "second",
					Expression: "return first + 1.0",
					RawKey:     distchannel.NewKey(1, 6),
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{
					{
						Name: "first",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   int(first.Key()),
					},
					{
						Name: "second",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   int(second.Key()),
					},
				}), nil)
				MustSucceed(analyze(ctx, a, first))
				MustSucceed(analyze(ctx, a, second))
				third := formula{
					Name:       "third",
					Expression: "return first + second",
					RawKey:     distchannel.NewKey(1, 7),
				}
				res := MustSucceed(analyze(ctx, a, third))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)

		It(
			"Should resolve an analyzed derivative as a float64 channel",
			func(ctx SpecContext) {
				deriv := formula{
					Name:       "deriv",
					Expression: "return sensor",
					RawKey:     distchannel.NewKey(1, 2),
					Operations: []calculation.Operation{
						{Variant: calculation.DerivativeOperation{}},
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   1,
					},
					{
						Name: "deriv",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   int(deriv.Key()),
					},
				}), nil)
				MustSucceed(analyze(ctx, a, deriv))
				res := MustSucceed(analyze(ctx, a, formula{
					Name:       "calc",
					Expression: "return deriv",
					RawKey:     distchannel.NewKey(1, 3),
				}))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)

		It(
			"Should resolve an analyzed derivative that is not stored yet as a "+
				"float64 channel",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
					ID:   1,
				}}), nil)
				MustSucceed(analyze(ctx, a, formula{
					Name:       "deriv",
					Expression: "return sensor",
					Operations: []calculation.Operation{
						{Variant: calculation.DerivativeOperation{}},
					},
				}))
				res := MustSucceed(analyze(ctx, a, formula{
					Name:       "calc",
					Expression: "return deriv",
				}))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)

		It(
			"Should resolve a name to a stored channel before an unstored one",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				MustSucceed(analyze(ctx, a, formula{
					Name:       "sensor",
					Expression: "return 1",
				}))
				res := MustSucceed(analyze(ctx, a, formula{
					Name:       "calc",
					Expression: "return sensor * 2.0",
				}))
				Expect(res.Deps).To(ConsistOf(channel.Key(10)))
			},
		)

		It(
			"Should still resolve by name when the channel has key 0",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				sensor := formula{
					Name:       "sensor",
					Expression: "return 1.0",
				}
				MustSucceed(analyze(ctx, a, sensor))
				calc := formula{
					Name:       "calc",
					Expression: "return sensor + 1.0",
				}
				res := MustSucceed(analyze(ctx, a, calc))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)

		It(
			"Should refuse a channel in a folder that is not stored yet",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				Expect(a.AnalyzeExpression(
					ctx,
					channel.Channel{Name: "calc", Group: new(uuid.New())},
					"return 1.0",
					false,
					nil,
				)).Error().To(MatchError(
					`cannot analyze channel "calc": it is in a folder and not stored ` +
						"yet",
				))
			},
		)
	})

	Describe("Error Handling", func() {
		It("Should return an error for invalid syntax", func(ctx SpecContext) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
			ch := formula{Name: "calc", Expression: "return {{invalid"}
			Expect(
				analyze(ctx, a, ch),
			).Error().
				To(MatchError(ContainSubstring("extraneous input")))
		})

		It(
			"Should return an error for an undefined channel reference",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				ch := formula{
					Name:       "calc",
					Expression: "return nonexistent + 1",
				}
				res, err := analyze(ctx, a, ch)
				Expect(err).To(And(
					BeAssignableToTypeOf(&diagnostics.Diagnostics{}),
					MatchError(ContainSubstring("undefined symbol")),
				))
				Expect(res.Unresolved).To(ConsistOf("nonexistent"))
			},
		)

		It(
			"Should return zero AnalysisResult on parse error",
			func(ctx SpecContext) {
				a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
				ch := formula{Name: "calc", Expression: "return {{invalid"}
				Expect(analyze(ctx, a, ch)).Error().
					To(MatchError(ContainSubstring("extraneous input")))
			},
		)

		It("Should refuse a statement that returns no value", func(
			ctx SpecContext,
		) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
			ch := formula{Name: "calc", Expression: "x := 1.0"}
			res, err := analyze(ctx, a, ch)
			Expect(err).To(And(
				BeAssignableToTypeOf(&diagnostics.Diagnostics{}),
				MatchError(ContainSubstring(`"calc" returns no value`)),
			))
			Expect(res.Deps).To(Equal(channel.Keys{}))
			Expect(res.ChanDataType).To(BeZero())
		})

		It("Should return the channels that an expression with no value reads",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   10,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				res, err := analyze(ctx, a, formula{
					Name:       "calc",
					Expression: "x := sensor * 2.0",
				})
				Expect(err).To(MatchError(ContainSubstring(`"calc" returns no value`)))
				Expect(res.Deps).To(Equal(channel.Keys{10}))
				Expect(res.ChanDataType).To(BeZero())
			},
		)

		It("Should not resolve program.exit, which stops an Arc task", func(
			ctx SpecContext,
		) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
			res, err := analyze(ctx, a, formula{
				Name:       "calc",
				Expression: "program.exit()\nreturn 1.0",
			})
			Expect(err).To(MatchError(ContainSubstring("undefined symbol: program")))
			Expect(res.Unresolved).To(BeEmpty())
		})

		It("Should return unresolved names on analysis error", func(ctx SpecContext) {
			a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
			ch := formula{Name: "calc", Expression: "return nonexistent + 1"}
			res, err := analyze(ctx, a, ch)
			Expect(err).To(MatchError(ContainSubstring("undefined symbol")))
			Expect(res.ChanDataType).To(BeZero())
			Expect(res.Unresolved).To(ConsistOf("nonexistent"))
		})
	})

	Describe("Derivative Operation Type Override", func() {
		DescribeTable(
			"Should infer the DataType from the operations",
			func(ctx SpecContext, ops []calculation.Operation, expected telem.DataType) {
				r := StaticResolver{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   1,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{
					Name:       "calc",
					Expression: "return sensor",
					Operations: ops,
				}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(expected))
				Expect(res.ExpressionReturnType).To(Equal(types.I32()))
			},
			Entry(
				"derivative",
				[]calculation.Operation{{Variant: calculation.DerivativeOperation{}}},
				telem.Float64T,
			),
			Entry(
				"derivative then max",
				[]calculation.Operation{
					{Variant: calculation.DerivativeOperation{}},
					{Variant: calculation.MaxOperation{}},
				},
				telem.Float64T,
			),
			Entry(
				"derivative then avg",
				[]calculation.Operation{
					{Variant: calculation.DerivativeOperation{}},
					{Variant: calculation.AvgOperation{}},
				},
				telem.Float64T,
			),
			Entry(
				"avg",
				[]calculation.Operation{{Variant: calculation.AvgOperation{}}},
				telem.Int32T,
			),
		)
	})

	Describe("Resolver Fallback", func() {
		It(
			"Should fall back to the underlying resolver for symbols not in the temp cache",
			func(ctx SpecContext) {
				r := StaticResolver{
					{
						Name: "external",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   100,
					},
				}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				ch := formula{Name: "calc", Expression: "return external * 2.0"}
				res := MustSucceed(analyze(ctx, a, ch))
				Expect(res.ChanDataType).To(Equal(telem.Float64T))
			},
		)
	})
	Describe("Dependency Removed During Analysis", func() {
		DescribeTable(
			"Should never report an analyzed channel without a data type",
			func(ctx SpecContext, found int) {
				r := &disappearingResolver{found: found}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				res, err := analyze(ctx, a, formula{
					Name:       "calc",
					Expression: "return 100 / base",
				})
				if err == nil {
					Expect(res.ChanDataType).To(Equal(telem.Int64T))
				}
			},
			disappearingEntries(),
		)

		It(
			"Should resolve a dependency the same way throughout one analysis",
			func(ctx SpecContext) {
				r := &disappearingResolver{found: 1}
				a := compiler.NewAnalyzer(resolver.ForEvery(r), nil)
				res := MustSucceed(analyze(ctx, a, formula{
					Name:       "calc",
					Expression: "return 100 / base",
				}))
				Expect(res.ChanDataType).To(Equal(telem.Int64T))
				Expect(r.calls).To(Equal(1))
			},
		)
	})
})

// disappearingResolver resolves "base" for its first found lookups, then reports it
// missing, as a rename that commits during analysis would.
type disappearingResolver struct {
	found int
	calls int
}

func (r *disappearingResolver) Resolve(
	_ context.Context,
	name string,
) (*symbol.Symbol, error) {
	if name != "base" {
		return nil, query.ErrNotFound
	}
	r.calls++
	if r.calls > r.found {
		return nil, query.ErrNotFound
	}
	return &symbol.Symbol{
		Name: "base",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.I64()),
		ID:   10,
	}, nil
}

func (r *disappearingResolver) ResolveKey(
	context.Context,
	uint32,
) (*symbol.Symbol, error) {
	return nil, query.ErrNotFound
}

func (r *disappearingResolver) Search(
	context.Context,
	string,
) ([]*symbol.Symbol, error) {
	return nil, nil
}

func disappearingEntries() []TableEntry {
	entries := make([]TableEntry, 0, 20)
	for found := range 20 {
		entries = append(entries, Entry(fmt.Sprintf("found %d times", found), found))
	}
	return entries
}

var _ = Describe("Scopes", func() {
	sensor := symbol.Symbol{
		Name: "sensor",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
		ID:   10,
	}

	It("Should give the scope at a position, where a local variable binds", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{sensor}), nil)
		res := MustSucceed(analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "sensor := 1.0\nreturn sensor",
		}))
		Expect(res.Scoped()).To(BeTrue())
		sym := MustSucceed(res.ScopeAt(2, 7).Resolve(ctx, "sensor"))
		Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
	})

	It("Should bind a channel on the first line", func(ctx SpecContext) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{sensor}), nil)
		res := MustSucceed(analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "return sensor",
		}))
		sym := MustSucceed(res.ScopeAt(1, 7).Resolve(ctx, "sensor"))
		Expect(sym.Kind).To(Equal(symbol.KindChannel))
	})

	It("Should hold the scopes of an expression that does not compile", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{sensor}), nil)
		res, err := analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "x := missing\nreturn sensor",
		})
		Expect(err).To(MatchError(ContainSubstring("missing")))
		Expect(res.Scoped()).To(BeTrue())
		sym := MustSucceed(res.ScopeAt(2, 7).Resolve(ctx, "sensor"))
		Expect(sym.Kind).To(Equal(symbol.KindChannel))
	})

	It("Should hold only the scopes of an expression that returns no value", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{sensor}), nil)
		res, err := analyze(ctx, a, formula{
			Name:       "calc",
			Expression: "sensor := 1.0\nx := sensor + 1",
		})
		Expect(err).To(MatchError(ContainSubstring("returns no value")))
		Expect(res.ChanDataType).To(BeZero())
		Expect(res.ExpressionReturnType).To(BeZero())
		Expect(res.Deps).To(BeEmpty())
		Expect(res.Reads).To(BeEmpty())
		Expect(res.Unresolved).To(BeEmpty())
		Expect(res.Scoped()).To(BeTrue())
		sym := MustSucceed(res.ScopeAt(2, 0).Resolve(ctx, "sensor"))
		Expect(sym.Kind).ToNot(Equal(symbol.KindChannel))
	})

	It("Should hold no scope for an expression that does not parse", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{sensor}), nil)
		res, err := analyze(ctx, a, formula{Name: "calc", Expression: "return ("})
		Expect(err).To(And(
			BeAssignableToTypeOf(&diagnostics.Diagnostics{}),
			MatchError(ContainSubstring("syntax error")),
		))
		Expect(res.Scoped()).To(BeFalse())
		Expect(res.ScopeAt(1, 0)).To(BeNil())
	})
})

var _ = Describe("Projects", func() {
	symbolOf := func(name string, key int, t types.Type) symbol.Symbol {
		return symbol.Symbol{
			Name: name,
			Kind: symbol.KindChannel,
			Type: types.Chan(t),
			ID:   key,
		}
	}
	stand3, stand4 := uuid.New(), uuid.New()

	It("Should read the channel of the project of each output", func(ctx SpecContext) {
		at3 := symbolOf("pt_01", 3, types.F32())
		at4 := symbolOf("pt_01", 4, types.I64())
		a := compiler.NewAnalyzer(func(
			reader *project.Key,
			_ ...channel.UnitUse,
		) arc.SymbolResolver {
			switch lo.FromPtr(reader) {
			case stand3:
				return StaticResolver{at3}
			case stand4:
				return StaticResolver{at4}
			default:
				return StaticResolver{}
			}
		}, nil)
		analyzeIn := func(
			reader *project.Key,
			key channel.Key,
		) (compiler.AnalysisResult, error) {
			output := channel.Channel{Name: "doubled", Project: reader, RawKey: key}
			return a.AnalyzeExpression(ctx, output, "return pt_01 * 2", false, nil)
		}
		Expect(MustSucceed(analyzeIn(&stand3, distchannel.NewKey(1, 9))).Deps).
			To(ConsistOf(channel.Key(at3.ID)))
		Expect(MustSucceed(analyzeIn(&stand4, distchannel.NewKey(1, 10))).Deps).
			To(ConsistOf(channel.Key(at4.ID)))
		res, err := analyzeIn(nil, distchannel.NewKey(1, 11))
		Expect(err).To(MatchError(ContainSubstring("undefined symbol: pt_01")))
		Expect(res.Unresolved).To(ConsistOf("pt_01"))
	})

	It("Should keep apart two outputs with one path that are not stored yet", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		analyzeIn := func(
			reader *project.Key,
			name, expression string,
		) (compiler.AnalysisResult, error) {
			output := channel.Channel{Name: name, Project: reader}
			return a.AnalyzeExpression(ctx, output, expression, false, nil)
		}
		MustSucceed(analyzeIn(&stand3, "total", "return 1.0"))
		MustSucceed(analyzeIn(&stand4, "total", "return 1"))
		in3 := MustSucceed(analyzeIn(&stand3, "copy", "return total"))
		Expect(in3.ChanDataType).To(Equal(telem.Float64T))
		in4 := MustSucceed(analyzeIn(&stand4, "copy", "return total"))
		Expect(in4.ChanDataType).To(Equal(telem.Int64T))
		wide, err := analyzeIn(nil, "copy", "return total")
		Expect(err).To(MatchError(ContainSubstring("undefined symbol: total")))
		Expect(wide.Unresolved).To(ConsistOf("total"))
	})

	It("Should read from a project a global output that is not stored yet", func(
		ctx SpecContext,
	) {
		a := compiler.NewAnalyzer(resolver.ForEvery(StaticResolver{}), nil)
		MustSucceed(a.AnalyzeExpression(
			ctx, channel.Channel{Name: "total"}, "return 1", false, nil,
		))
		copied := channel.Channel{Name: "copy", Project: &stand3}
		res := MustSucceed(a.AnalyzeExpression(ctx, copied, "return total", false, nil))
		Expect(res.ChanDataType).To(Equal(telem.Int64T))
	})
})
