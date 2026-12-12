// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/x/compare"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

type searchTracker struct {
	inner        symbol.Resolver
	searchCalled bool
}

func (s *searchTracker) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	return s.inner.Resolve(ctx, name)
}

func (s *searchTracker) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	return s.inner.ResolveKey(ctx, key)
}

func (s *searchTracker) Search(
	ctx context.Context,
	term string,
) ([]*symbol.Symbol, error) {
	s.searchCalled = true
	return s.inner.Search(ctx, term)
}

func resolveErr(bCtx SpecContext, scope *symbol.Symbol, name string) error {
	_, err := scope.Resolve(bCtx, name)
	return err
}

var _ = Describe("Symbol Suggestions", func() {
	Describe("LevenshteinDistance", func() {
		DescribeTable("should calculate correct edit distance",
			func(a, b string, expected int) {
				Expect(compare.LevenshteinDistance(a, b)).To(Equal(expected))
			},
			Entry("identical strings", "hello", "hello", 0),
			Entry("empty strings", "", "", 0),
			Entry("first empty", "", "abc", 3),
			Entry("second empty", "abc", "", 3),
			Entry("single substitution", "cat", "bat", 1),
			Entry("single insertion", "cat", "cats", 1),
			Entry("single deletion", "cats", "cat", 1),
			Entry("multiple edits", "kitten", "sitting", 3),
			Entry("completely different", "abc", "xyz", 3),
			Entry("typo - missing letter", "temperatur", "temperature", 1),
			Entry("typo - extra letter", "temperaturee", "temperature", 1),
			Entry("typo - swapped letters", "teh", "the", 2),
			Entry("case sensitive", "Hello", "hello", 1),
		)
	})

	Describe("SuggestSimilar", func() {
		It("should suggest similar symbol names", func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "temperature", Kind: symbol.KindVariable},
				),
			)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "pressure", Kind: symbol.KindVariable},
				),
			)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "humidity", Kind: symbol.KindVariable},
				),
			)

			suggestions := root.SuggestSimilar(bCtx, "temperatur", 2)
			Expect(suggestions).To(ContainElement("temperature"))
		})

		It(
			"should return empty slice when no similar symbols exist",
			func(bCtx SpecContext) {
				root := symbol.NewRoot(nil, nil)
				MustSucceed(
					root.Add(bCtx, symbol.Symbol{Name: "x", Kind: symbol.KindVariable}),
				)

				suggestions := root.SuggestSimilar(bCtx, "temperature", 2)
				Expect(suggestions).To(BeEmpty())
			},
		)

		It("should respect maxSuggestions limit", func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "cat", Kind: symbol.KindVariable}),
			)
			MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "bat", Kind: symbol.KindVariable}),
			)
			MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "rat", Kind: symbol.KindVariable}),
			)
			MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "hat", Kind: symbol.KindVariable}),
			)

			suggestions := root.SuggestSimilar(bCtx, "mat", 2)
			Expect(suggestions).To(HaveLen(2))
		})

		It("should search parent scopes", func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "globalVar", Kind: symbol.KindVariable},
				),
			)

			child := MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "block", Kind: symbol.KindBlock}),
			)

			suggestions := child.SuggestSimilar(bCtx, "globalVa", 2)
			Expect(suggestions).To(ContainElement("globalVar"))
		})

		It("should sort suggestions by distance", func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "test", Kind: symbol.KindVariable}),
			)
			MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "tests", Kind: symbol.KindVariable}),
			)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "testing", Kind: symbol.KindVariable},
				),
			)

			suggestions := root.SuggestSimilar(bCtx, "tset", 3)
			Expect(suggestions).ToNot(BeEmpty())
			Expect(suggestions[0]).To(Equal("test"))
		})

		It("should not include exact matches", func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "temperature", Kind: symbol.KindVariable},
				),
			)

			suggestions := root.SuggestSimilar(bCtx, "temperature", 2)
			Expect(suggestions).NotTo(ContainElement("temperature"))
		})
	})

	Describe("Resolve with suggestions", func() {
		It("should return UndefinedSymbolError with lazy hint", func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			MustSucceed(
				root.Add(
					bCtx,
					symbol.Symbol{Name: "temperature", Kind: symbol.KindVariable},
				),
			)

			Expect(root.Resolve(bCtx, "temperatur")).Error().
				To(MatchError(ContainSubstring("undefined symbol: temperatur")))

			undefinedErr := MustBeOk(errors.AsType[*symbol.UndefinedSymbolError](
				resolveErr(bCtx, root, "temperatur"),
			))
			Expect(
				undefinedErr.GetHint(),
			).To(ContainSubstring("did you mean: temperature?"))
		})

		It(
			"should not include suggestions when none are close enough",
			func(bCtx SpecContext) {
				root := symbol.NewRoot(nil, nil)
				MustSucceed(
					root.Add(bCtx, symbol.Symbol{Name: "x", Kind: symbol.KindVariable}),
				)

				Expect(root.Resolve(bCtx, "unknownSymbol")).Error().
					To(MatchError("undefined symbol: unknownSymbol"))

				undefinedErr := MustBeOk(errors.AsType[*symbol.UndefinedSymbolError](
					resolveErr(bCtx, root, "unknownSymbol"),
				))
				Expect(undefinedErr.GetHint()).To(BeEmpty())
			},
		)
	})

	Describe("Channels that Arc cannot read by path", func() {
		hint := func(
			bCtx SpecContext,
			name string,
			channels []string,
			options ...symbol.RootOption,
		) string {
			GinkgoHelper()
			resolver := make(StaticResolver, len(channels))
			for i, ch := range channels {
				resolver[i] = symbol.Symbol{Name: ch, Kind: symbol.KindChannel}
			}
			root := symbol.NewRoot(resolver, nil, options...)
			return MustBeOk(errors.AsType[*symbol.UndefinedSymbolError](
				resolveErr(bCtx, root, name),
			)).GetHint()
		}

		It("Should offer a folder rename when the closest channel is unreadable",
			func(bCtx SpecContext) {
				Expect(hint(bCtx, "Stand A.pressur", []string{"Stand A.pressure"})).
					To(Equal(
						`folder "Stand A" cannot be read in Arc yet. rename the folder`,
					))
			})

		DescribeTable("Should list each readable path and each folder to rename of a "+
			"bare name that channels in folders hold, in any key order", func(
			bCtx SpecContext,
			channels []string,
			expected string,
		) {
			reversed := slices.Clone(channels)
			slices.Reverse(reversed)
			Expect(hint(bCtx, "pressure", channels)).To(Equal(expected))
			Expect(hint(bCtx, "pressure", reversed)).To(Equal(expected))
		},
			Entry(
				"readable and unreadable folders",
				[]string{
					"Stand B.pressure",
					"rig.pressure",
					"Stand A.pressure",
					"plant.pressure",
					"Stand A.sub.pressure",
					"plant.mypressure",
					"pressures",
				},
				`did you mean: plant.pressure, rig.pressure? folder "Stand A" `+
					`cannot be read in Arc yet. rename the folder. folder "Stand B" `+
					`cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"only an unreadable folder",
				[]string{"pressures", "Stand A.pressure"},
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"only readable folders",
				[]string{"rig.pressure", "plant.pressure"},
				"did you mean: plant.pressure, rig.pressure?",
			),
		)

		DescribeTable("Should name no channel when the root hides channel names", func(
			bCtx SpecContext,
			name string,
			channels []string,
			expected string,
		) {
			hidden := symbol.WithChannelNamesHidden(true)
			Expect(hint(bCtx, name, channels, hidden)).To(Equal(expected))
		},
			Entry(
				"a bare name that channels in folders have",
				"pressure",
				[]string{"rig.pressure", "Stand A.pressure", "pressures"},
				`channels in folders have the name "pressure". read one by its path`,
			),
			Entry(
				"a similar channel",
				"pressur",
				[]string{"pressure"},
				`no channel has the name "pressur". open it in the editor to see `+
					`similar names`,
			),
			Entry(
				"a similar path",
				"stand.pressur",
				[]string{"stand.pressure"},
				`no channel has the name "stand.pressur". open it in the editor to `+
					`see similar names`,
			),
			Entry(
				"a similar path that Arc cannot read",
				"Stand A.pressur",
				[]string{"Stand A.pressure"},
				`no channel has the name "Stand A.pressur". open it in the editor to `+
					`see similar names`,
			),
			Entry("no similar channel", "pressur", []string{"temperature"}, ""),
		)

		It("Should suggest a symbol that is not a channel when the root hides channel "+
			"names", func(bCtx SpecContext) {
			root := symbol.NewRoot(
				StaticResolver{{Name: "temperatures", Kind: symbol.KindChannel}},
				nil,
				symbol.WithChannelNamesHidden(true),
			)
			MustSucceed(root.Add(
				bCtx,
				symbol.Symbol{Name: "temperature", Kind: symbol.KindVariable},
			))
			Expect(MustBeOk(errors.AsType[*symbol.UndefinedSymbolError](
				resolveErr(bCtx, root, "temperatur"),
			)).GetHint()).To(Equal("did you mean: temperature?"))
		})

		It("Should drop an unreadable channel that is not the closest",
			func(bCtx SpecContext) {
				Expect(hint(
					bCtx,
					"stand.pressur",
					[]string{"stand.pressure", "stand.pressure x"},
				)).To(Equal("did you mean: stand.pressure?"))
			})

		It("Should read a dashed folder by the parser config of the root",
			func(bCtx SpecContext) {
				channels := []string{"stand-b.pressure"}
				Expect(hint(bCtx, "stand-b.pressur", channels)).To(Equal(
					`folder "stand-b" cannot be read in Arc yet. rename the folder`,
				))
				Expect(hint(
					bCtx,
					"stand-b.pressur",
					channels,
					symbol.WithParserConfig(parser.Config{AllowDashedNames: true}),
				)).To(Equal("did you mean: stand-b.pressure?"))
			})
	})

	Describe("Lazy suggestion performance", func() {
		It(
			"should not trigger Search on global resolver during Add",
			func(bCtx SpecContext) {
				tracker := &searchTracker{
					inner: StaticResolver{
						{Name: "builtin_fn", Kind: symbol.KindFunction},
					},
				}
				root := symbol.NewRoot(tracker, nil)
				MustSucceed(
					root.Add(
						bCtx,
						symbol.Symbol{Name: "alpha", Kind: symbol.KindVariable},
					),
				)
				MustSucceed(
					root.Add(
						bCtx,
						symbol.Symbol{Name: "beta", Kind: symbol.KindVariable},
					),
				)
				MustSucceed(
					root.Add(
						bCtx,
						symbol.Symbol{Name: "gamma", Kind: symbol.KindVariable},
					),
				)
				Expect(tracker.searchCalled).To(BeFalse())
			},
		)

		It(
			"should provide suggestions via diagnostics.Error with HintProvider",
			func(bCtx SpecContext) {
				root := symbol.NewRoot(nil, nil)
				MustSucceed(
					root.Add(
						bCtx,
						symbol.Symbol{Name: "temperature", Kind: symbol.KindVariable},
					),
				)

				d := diagnostics.Error(resolveErr(bCtx, root, "temperatur"), nil)
				Expect(d.Message).To(Equal("undefined symbol: temperatur"))
				Expect(d.Notes).To(HaveLen(1))
				Expect(
					d.Notes[0].Message,
				).To(ContainSubstring("did you mean: temperature?"))
			},
		)

		It(
			"should not add notes via diagnostics.Error when no suggestions exist",
			func(bCtx SpecContext) {
				root := symbol.NewRoot(nil, nil)
				MustSucceed(
					root.Add(bCtx, symbol.Symbol{Name: "x", Kind: symbol.KindVariable}),
				)

				d := diagnostics.Error(resolveErr(bCtx, root, "unknownSymbol"), nil)
				Expect(d.Message).To(Equal("undefined symbol: unknownSymbol"))
				Expect(d.Notes).To(BeEmpty())
			},
		)
	})
})
