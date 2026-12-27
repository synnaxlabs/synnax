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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Captures", func() {
	var inF, inG *symbol.Symbol
	BeforeEach(func(ctx SpecContext) {
		channels := StaticResolver{
			pathChannel("pt", 1),
			pathChannel("stand.pt", 2),
			pathChannel("valves.open", 3),
		}
		root := symbol.NewRoot(channels, []*symbol.Symbol{
			{Name: "len", Kind: symbol.KindFunction},
			{Name: "hidden", Kind: symbol.KindFunction, Internal: true},
			{Name: "math", Kind: symbol.KindModule},
			{
				Name: "ambient_pt",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
			},
		})
		valves := &symbol.Symbol{Name: "valves", Kind: symbol.KindModule}
		valves.AddChild(
			&symbol.Symbol{Name: "open", Kind: symbol.KindFunction},
			&symbol.Symbol{Name: "secret", Kind: symbol.KindFunction, Internal: true},
		)
		lib := &symbol.Symbol{Name: "lib", Kind: symbol.KindModule, UserDefined: true}
		lib.AddChild(
			&symbol.Symbol{Name: "pub", Kind: symbol.KindFunction, Exported: true},
			&symbol.Symbol{Name: "priv", Kind: symbol.KindFunction},
		)
		for _, alias := range []symbol.Symbol{
			{Name: "valves", Kind: symbol.KindModuleAlias, Target: valves},
			{Name: "lib", Kind: symbol.KindModuleAlias, Target: lib},
			{Name: "broken", Kind: symbol.KindModuleAlias},
			{Name: "top", Kind: symbol.KindVariable, Type: types.F64()},
		} {
			MustSucceed(root.Add(ctx, alias))
		}
		inF = MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: "f",
			Kind: symbol.KindFunction,
		}))
		MustSucceed(inF.Add(ctx, symbol.Symbol{
			Name: "x",
			Kind: symbol.KindVariable,
			Type: types.F64(),
		}))
		inG = MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: "g",
			Kind: symbol.KindFunction,
		}))
	})

	DescribeTable("Should capture a bare name that a symbol other than a channel takes",
		func(name string) {
			Expect(inF.Captures(name)).To(BeTrue())
		},
		Entry("a variable that the scope declares", "x"),
		Entry("a variable that a scope above declares", "top"),
		Entry("a function", "g"),
		Entry("an ambient symbol", "len"),
		Entry("an import alias", "valves"),
	)

	DescribeTable("Should not capture a bare name that no other symbol takes",
		func(name string) {
			Expect(inF.Captures(name)).To(BeFalse())
		},
		Entry("a name that only a channel resolver holds", "pt"),
		Entry("an ambient channel", "ambient_pt"),
		Entry("an internal ambient symbol", "hidden"),
		Entry("a module that no import names", "math"),
	)

	It("Should not capture a name that another function declares", func() {
		Expect(inG.Captures("x")).To(BeFalse())
	})

	It("Should capture a name that a lexical resolver's scope declares", func() {
		synthetic := symbol.NewRoot(nil, nil)
		synthetic.SetLexicalResolver(inF)
		Expect(synthetic.Captures("x")).To(BeTrue())
		Expect(synthetic.Captures("pt")).To(BeFalse())
	})

	DescribeTable("Should capture a dotted name whose import alias holds the member",
		func(path string) {
			Expect(inF.Captures(path)).To(BeTrue())
		},
		Entry("a module member", "valves.open"),
		Entry("an exported member of a module of the user", "lib.pub"),
	)

	DescribeTable("Should not capture a dotted name that no import alias holds",
		func(path string) {
			Expect(inF.Captures(path)).To(BeFalse())
		},
		Entry("a member that the module lacks", "valves.close"),
		Entry("an internal member", "valves.secret"),
		Entry("a member that a module of the user does not export", "lib.priv"),
		Entry("three segments under an alias", "valves.open.cmd"),
		Entry("an alias whose import failed", "broken.open"),
		Entry("a head that a variable at the root holds", "top.pt"),
		Entry("a head that a variable in the scope holds", "x.pt"),
		Entry("a head that no symbol holds", "stand.pt"),
	)

	It("Should capture each path under a parameter that takes a sequence", func(
		ctx SpecContext,
	) {
		body := MustSucceed(inG.Root().Add(ctx, symbol.Symbol{
			Name: "monitor",
			Kind: symbol.KindStage,
		}))
		MustSucceed(body.Add(ctx, symbol.Symbol{
			Name: "stand",
			Kind: symbol.KindInput,
			Type: types.Sequence(),
		}))
		Expect(body.Captures("stand.pt")).To(BeTrue())
		Expect(body.ChannelText("stand.pt")).To(Equal("'stand.pt'"))
		Expect(inG.Captures("stand.pt")).To(BeFalse())
	})

	DescribeTable("ChannelText should quote a path that Arc does not read bare",
		func(path, text string) {
			Expect(inF.ChannelText(path)).To(Equal(text))
		},
		Entry("a free name", "pt", "pt"),
		Entry("a free path", "stand.pt", "stand.pt"),
		Entry("a name that a variable takes", "x", "'x'"),
		Entry("a path that a module member takes", "valves.open", "'valves.open'"),
		Entry("a path with a space", "Stand A.pt", "'Stand A.pt'"),
	)
})
