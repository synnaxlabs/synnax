// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"slices"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Loader", func() {
	var (
		sources map[string]string
		loads   map[string]int
		chans   = StaticResolver{
			{
				Name: "trig",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   100,
			},
			{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   101,
			},
			{
				Name: "outf",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   103,
			},
			{
				Name: "out8",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   102,
			},
			{
				Name: "outs",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.String()),
				ID:   103,
			},
			{
				Name: "m.a.cmd8",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
				ID:   104,
			},
		}
	)
	BeforeEach(func() {
		sources = map[string]string{}
		loads = map[string]int{}
	})
	source := func(_ context.Context, path string) (text.Module, error) {
		loads[path]++
		src, ok := sources[path]
		if !ok {
			return text.Module{}, errors.Wrapf(symbol.ErrModuleNotFound, "%q", path)
		}
		return text.Module{Text: text.Text{Raw: src}, Channels: chans}, nil
	}
	newRoot := func() *symbol.Symbol {
		loader := text.NewLoader(text.LoaderConfig{
			Source:  source,
			Ambient: stl.NewSymbols,
		})
		return symbol.NewRoot(chans, stl.NewSymbols(), symbol.WithModules(loader))
	}
	parse := func(source string) text.Text {
		GinkgoHelper()
		t, diag := text.Parse(text.Text{Raw: source})
		if diag != nil {
			Expect(diag).To(HaveNoDiagnostics())
		}
		return t
	}
	analyzeIR := func(
		ctx context.Context,
		source string,
	) (ir.IR, *diagnostics.Diagnostics) {
		GinkgoHelper()
		return text.Analyze(ctx, parse(source), newRoot())
	}
	analyze := func(ctx context.Context, source string) *diagnostics.Diagnostics {
		GinkgoHelper()
		_, diag := analyzeIR(ctx, source)
		return diag
	}
	analyzeModule := func(
		ctx context.Context,
		source string,
	) (ir.IR, *diagnostics.Diagnostics) {
		GinkgoHelper()
		return text.AnalyzeModule(ctx, parse(source), newRoot())
	}

	Describe("AnalyzeLinkedModule", func() {
		keys := func(i ir.IR) []string {
			return lo.Map(i.Functions, func(f ir.Function, _ int) string {
				return f.Key
			})
		}

		It("Should add the functions of each loaded module", func(ctx SpecContext) {
			sources["base"] = "export func one() i64 { return 1 }"
			sources["middle"] = "import base\n" +
				"export func two() i64 { return base.one() * 2 }"
			const src = "import middle\nexport func f() i64 { return middle.two() }"
			own, diag := analyzeModule(ctx, src)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(keys(own)).To(HaveExactElements("f"))
			linked, diag := text.AnalyzeLinkedModule(ctx, parse(src), newRoot())
			Expect(diag).To(HaveNoDiagnostics())
			Expect(keys(linked)).To(HaveExactElements("f", "base.one", "middle.two"))
		})

		It("Should analyze with a root that resolves no modules", func(
			ctx SpecContext,
		) {
			i, diag := text.AnalyzeLinkedModule(
				ctx,
				parse("export func f() i64 { return 1 }"),
				symbol.NewRoot(chans, stl.NewSymbols()),
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(keys(i)).To(HaveExactElements("f"))
		})

		It("Should return the errors of the module", func(ctx SpecContext) {
			_, diag := text.AnalyzeLinkedModule(
				ctx, parse("export func f() i64 { return missing }"), newRoot(),
			)
			Expect(diag.Errors()).To(HaveLen(1))
			Expect(diag.Errors()[0].Message).
				To(Equal("undefined symbol: missing"))
		})
	})

	Describe("Module.Channels", func() {
		channelIn := func(unit string) symbol.Resolver {
			GinkgoHelper()
			return StaticResolver{{
				Name: "p",
				Kind: symbol.KindChannel,
				Type: types.WithUnit(
					types.Chan(types.F64()), MustBeOK(units.Resolve(unit)),
				),
				ID: 105,
			}}
		}
		analyzeIn := func(
			ctx context.Context,
			modules map[string]symbol.Resolver,
		) *diagnostics.Diagnostics {
			GinkgoHelper()
			loader := text.NewLoader(text.LoaderConfig{
				Source: func(_ context.Context, path string) (text.Module, error) {
					return text.Module{
						Text: text.Text{
							Raw: "export func high() bool { return p > 1bar }",
						},
						Channels: modules[path],
					}, nil
				},
			})
			root := symbol.NewRoot(
				channelIn("K"), stl.NewSymbols(), symbol.WithModules(loader),
			)
			_, diag := text.Analyze(ctx, parse(
				"import (\n\ta\n\tb\n)\nfunc f() bool { return a.high() or b.high() }",
			), root)
			return diag
		}

		It("Should give each module its own channels", func(ctx SpecContext) {
			Expect(analyzeIn(ctx, map[string]symbol.Resolver{
				"a": channelIn("psi"), "b": channelIn("kPa"),
			})).To(HaveNoDiagnostics())
		})

		It(
			"Should report the module whose channel does not fit",
			func(ctx SpecContext) {
				diag := analyzeIn(ctx, map[string]symbol.Resolver{
					"a": channelIn("psi"), "b": channelIn("K"),
				})
				Expect(diag.Errors()).To(HaveLen(1), diag.String())
				Expect(diag.Errors()[0].Message).To(ContainSubstring(
					`module "b" does not compile: 1:33 incompatible dimensions: K vs bar`,
				))
			},
		)
	})

	Describe("An exported variable that names a copy of a body", func() {
		const module = `
export sequence fill(valve chan u8) {
    stage open {
        1 -> valve
    }
    stage close {
        0 -> valve
    }
}

export a := fill(out8)
hidden := fill(out8)
`
		BeforeEach(func() { sources["m"] = module })

		DescribeTable(
			"Should accept",
			func(ctx SpecContext, source string) {
				diag := analyze(ctx, source)
				Expect(diag).To(HaveNoDiagnostics())
			},
			Entry("a flow that starts it", "import m\n\ntrig == 1 => m.a"),
			Entry(
				"a flow that starts it at a stage",
				"import m\n\ntrig == 1 => m.a.close",
			),
			Entry("a flow that names it by the alias of the module",
				"import m as mm\n\ntrig == 1 => mm.a.close"),
			Entry("a write to a channel path that starts with its name",
				"import m\n\ntrig == 1 => m.a\ntrig -> m.a.cmd8"),
			Entry("a variable that names it", "import m\n\nu := m.a\ntrig == 1 => u"),
			Entry("a variable that a call of its body by name declares",
				"import m\n\nu := m.fill(valve=out8)\ntrig == 1 => u"),
			Entry("a stage of a variable that names it",
				"import m\n\nu := m.a\ntrig == 1 => u.close"),
		)

		DescribeTable("Should report",
			func(ctx SpecContext, source, message string) {
				diag := analyze(ctx, source)
				Expect(diag.String()).To(ContainSubstring(message))
			},
			Entry("a variable that the module does not export",
				"import m\n\ntrig == 1 => m.hidden",
				`[E4003]: not exported: 'hidden' in module "m"`),
			Entry("a stage of a variable that the module does not export",
				"import m\n\ntrig == 1 => m.hidden.close",
				`[E4003]: not exported: 'hidden' in module "m"`),
			Entry("a member that does not exist",
				"import m\n\ntrig == 1 => m.a.nope",
				"[E4011]: channel m.a.nope does not exist"),
			Entry(
				"a member that does not exist, alone on a line",
				"import m\n\nstage holder() {\nm.a.nope\n}\ntrig == 1 => holder()",
				"[E4011]: channel m.a.nope does not exist",
			),
			Entry(
				"a call of the variable alone on a line",
				"import m\n\nstage holder() {\nm.a(out8)\n}\ntrig == 1 => holder()",
				"[E3000]: not callable: 'm.a' names a variable of a sequence and takes "+
					"no arguments",
			),
			Entry(
				"a call of the variable in a flow",
				"import m\n\ntrig == 1 => m.a(out8)",
				"[E3000]: not callable: 'm.a' names a variable of a sequence and takes "+
					"no arguments",
			),
			Entry(
				"a call of a stage of the variable in a flow",
				"import m\n\ntrig == 1 => m.a.close(out8)",
				"[E3000]: not callable: 'm.a' names a variable of a sequence and "+
					"takes no arguments",
			),
			Entry("a variable that names a stage of the variable",
				"import m\n\nb := m.a.close",
				"3:0 error [E3010]: invalid assignment: 'b' cannot name the member "+
					"'m.a.close'"),
			Entry("an arrow in front of the variable",
				"import m\n\ntrig -> m.a",
				"'->' cannot start a stage or sequence, use '=>'"),
			Entry("an arrow in front of a stage of the variable",
				"import m\n\ntrig -> m.a.close",
				"'->' cannot start a stage or sequence, use '=>'"),
		)

		DescribeTable(
			"Should report the variable alone on a line at that line",
			func(ctx SpecContext, name, message string) {
				diag := analyze(ctx, "import m\n\nstage holder() {\n    "+name+"\n}")
				Expect(diag.String()).To(ContainSubstring(
					"4:4 error [E5005]: invalid transition target: " + message,
				))
				Expect(diag.Errors()).To(HaveLen(1), diag.String())
			},
			Entry("the variable", "m.a",
				"a line of stage 'holder' cannot go to the top-level variable 'm.a'"),
			Entry("a stage of the variable", "m.a.close",
				"'m.a.close' already runs in 'm.a'"),
		)

		It("Should report a member inside a stage of the variable", func(
			ctx SpecContext,
		) {
			sources["m"] = `
export sequence fill(valve chan u8) {
    stage hold {
        stage watch {
            1 -> valve
        }
    }
}

export a := fill(out8)
`
			diag := analyze(ctx, "import m\n\ntrig == 1 => m.a.hold.watch")
			Expect(diag.String()).To(And(
				ContainSubstring("[E5019]: partial start of a stage: "+
					"'m.a.hold.watch' is inside the stage 'hold'"),
				ContainSubstring("Use m.a.hold"),
			))
		})

		It("Should bind the flows of the program to the scope of the module", func(
			ctx SpecContext,
		) {
			i, diag := analyzeIR(
				ctx,
				"import m\n\ntrig == 1 => m.a\ntrig == 1 => m.a.close",
			)
			Expect(diag).To(HaveNoDiagnostics())
			scopes := lo.Filter(
				slices.Concat(i.Root.Strata...),
				func(m ir.Member, _ int) bool {
					return m.Scope != nil && m.Scope.Key == "m.$a_0"
				},
			)
			Expect(scopes).To(HaveLen(1))
			Expect(scopes[0].Scope.Activations).To(ConsistOf(
				HaveField("Path", BeEmpty()),
				HaveField("Path", Equal([]string{"close"})),
			))
		})

		It("Should bind the flows of a variable that names it to that scope", func(
			ctx SpecContext,
		) {
			i, diag := analyzeIR(
				ctx,
				"import m\n\nu := m.a\ntrig == 1 => u\ntrig == 1 => u.close",
			)
			Expect(diag).To(HaveNoDiagnostics())
			keys := lo.Map(
				slices.Concat(i.Root.Strata...),
				func(m ir.Member, _ int) string { return m.Key() },
			)
			Expect(keys).ToNot(ContainElement("u"))
			Expect(findMember(i.Root, "m.$a_0").Scope.Activations).To(ConsistOf(
				HaveField("Path", BeEmpty()),
				HaveField("Path", Equal([]string{"close"})),
			))
		})

		Describe("A variable of the module with a flow that starts the copy", func() {
			// waiter is a variable whose stage starts target, which it takes as run.
			waiter := func(target, argument string) string {
				return `
export stage starter(run sequence) {
    trig == 1 => ` + target + `
}

export waiter := starter(` + argument + `)
`
			}
			It("Should keep that flow beside the flows of the program", func(
				ctx SpecContext,
			) {
				sources["m"] = module + waiter("run", "a")
				i, diag := analyzeIR(ctx, "import m\n\ntrig == 1 => m.a.close")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(findMember(i.Root, "m.$a_0").Scope.Activations).To(ConsistOf(
					HaveField("Path", BeEmpty()),
					HaveField("Path", Equal([]string{"close"})),
				))
			})

			It("Should bind that flow to the scope of a module it imports", func(
				ctx SpecContext,
			) {
				sources["outer"] = "import m\n" + waiter("run.close", "m.a")
				i, diag := analyzeIR(ctx, "import outer\n\ntrig == 1 => outer.waiter")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(findMember(i.Root, "m.$a_0").Scope.Activations).To(ConsistOf(
					HaveField("Path", Equal([]string{"close"})),
				))
			})
		})
	})

	DescribeTable(
		"Should read a module's name for a channel in the unit of the importer",
		func(ctx SpecContext, importer, program, message string) {
			channelIn := func(unit string) symbol.Resolver {
				return StaticResolver{
					{
						Name: "p",
						Kind: symbol.KindChannel,
						Type: types.Chan(units.In(types.F64(), unit)),
						ID:   105,
					},
					chans[0],
				}
			}
			loader := text.NewLoader(text.LoaderConfig{
				Source: func(context.Context, string) (text.Module, error) {
					return text.Module{
						Text:     text.Text{Raw: "export limit := p"},
						Channels: channelIn("psi"),
					}, nil
				},
			})
			_, diag := text.Analyze(ctx, parse("import m\n"+program), symbol.NewRoot(
				channelIn(importer), stl.NewSymbols(), symbol.WithModules(loader),
			))
			if message == "" {
				Expect(diag).To(HaveNoDiagnostics())
				return
			}
			Expect(diag.String()).To(ContainSubstring(message))
		},
		Entry("in a comparison that fits",
			"K", "func f() bool { return m.limit > 5K }", ""),
		Entry(
			"in a comparison that fits only the module",
			"K",
			"func f() bool { return m.limit > 5psi }",
			"incompatible dimensions",
		),
		Entry("in a product that takes no reading",
			"°C", "func f() f64 { return f64(m.limit * 2s) }",
			"m.limit is a reading in °C"),
	)

	It("Should let editor requests resolve a module's name for a channel at once", func(
		ctx SpecContext,
	) {
		sources["m"] = "export limit := trig\nexport fire := trig"
		i, diag := analyzeIR(ctx, "import m\nfunc f() u8 { return m.fire }")
		Expect(diag).To(HaveNoDiagnostics())
		var requests sync.WaitGroup
		for range 8 {
			requests.Go(func() {
				defer GinkgoRecover()
				for range 100 {
					limit := MustSucceed(i.Symbols.ResolveName(
						ctx,
						parser.Name{Head: "m", Tail: "limit"},
						symbol.WithoutUsageTracking,
					))
					Expect(limit.Name).To(Equal("limit"))
				}
			})
		}
		requests.Wait()
	})

	DescribeTable("Should give the hint of a member that a module does not hold",
		func(ctx SpecContext, hidden bool, hint gomegatypes.GomegaMatcher) {
			sources["pumps"] = `export func f() i64 { return 1 }`
			loader := text.NewLoader(text.LoaderConfig{
				Source:             source,
				Ambient:            stl.NewSymbols,
				ChannelNamesHidden: hidden,
			})
			root := symbol.NewRoot(
				chans,
				stl.NewSymbols(),
				symbol.WithModules(loader),
				symbol.WithChannelNamesHidden(hidden),
			)
			_, diag := text.Analyze(
				ctx,
				parse("import pumps\nfunc g() u8 { return pumps.trip }"),
				root,
			)
			Expect(diag.String()).To(SatisfyAll(ContainSubstring("trip"), hint))
		},
		Entry("with the similar channel on a root that shows channel names",
			false,
			ContainSubstring("trig"),
		),
		Entry("with no channel on a root that hides channel names",
			true,
			Not(ContainSubstring("trig")),
		),
	)

	Describe("Resolution", func() {
		It(
			"Should record the channels that a module reads in the root of the module, "+
				"not in the root that imports it",
			func(ctx SpecContext) {
				sources["m"] = "export func f() i64 {\n\treturn out\n}"
				loader := text.NewLoader(text.LoaderConfig{
					Source:  source,
					Ambient: stl.NewSymbols,
				})
				root := symbol.NewRoot(
					chans,
					stl.NewSymbols(),
					symbol.WithModules(loader),
				)
				_, diag := text.Analyze(
					ctx,
					parse("import m\n\nfunc g() i64 {\n\treturn m.f() + i64(trig)\n}"),
					root,
				)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(root.ResolvedChannels()).
					To(Equal(map[string]uint32{"trig": 100}))
				Expect(MustSucceed(loader.Resolve(ctx, "m")).ResolvedChannels()).
					To(Equal(map[string]uint32{"out": 101}))
			},
		)

		DescribeTable(
			"Should record the channels that a module reads in the root of the module "+
				"and not in the root of the flow that calls it",
			func(ctx SpecContext, flow string) {
				sources["m"] = "export func f() i64 {\n\treturn i64(trig)\n}"
				loader := text.NewLoader(text.LoaderConfig{
					Source:  source,
					Ambient: stl.NewSymbols,
				})
				root := symbol.NewRoot(
					chans,
					stl.NewSymbols(),
					symbol.WithModules(loader),
				)
				_, diag := text.Analyze(ctx, parse("import m\n\n"+flow), root)
				Expect(diag).To(HaveNoDiagnostics())
				Expect(root.ResolvedChannels()).
					To(Equal(map[string]uint32{"out": 101}))
				Expect(MustSucceed(loader.Resolve(ctx, "m")).ResolvedChannels()).
					To(Equal(map[string]uint32{"trig": 100}))
			},
			Entry("as the head of the flow", "m.f() -> out"),
			Entry("in an expression at the head of the flow", "m.f() * 2 -> out"),
		)

		It(
			"Should resolve an exported function of a user module",
			func(ctx SpecContext) {
				sources["m"] = `export func f() i64 { return 1 }`
				diag := analyze(ctx, "import m\n\ntrig -> m.f() -> out")
				Expect(diag).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should read a user module constant and a math constant the same way",
			func(ctx SpecContext) {
				sources["m"] = `export limit := 5`
				i, diag := analyzeIR(
					ctx,
					"import (m math)\n\nm.limit -> out\nmath.inf -> outf",
				)
				Expect(diag).To(HaveNoDiagnostics())
				var constants []string
				for _, n := range i.Nodes {
					if n.Type == "constant" {
						constants = append(constants, n.Key)
					}
				}
				Expect(constants).To(HaveLen(2))
			},
		)

		It("Should hide a member that is not exported", func(ctx SpecContext) {
			sources["m"] = `func f() i64 { return 1 }`
			diag := analyze(ctx, "import m\n\ntrig -> m.f() -> out")
			Expect(diag.String()).To(
				ContainSubstring(`[E4003]: not exported: 'f' in module "m"`),
			)
		})

		It("Should bind an alias", func(ctx SpecContext) {
			sources["m"] = `export func f() i64 { return 1 }`
			diag := analyze(ctx, "import m as mm\n\ntrig -> mm.f() -> out")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should resolve a module by its full path", func(ctx SpecContext) {
			sources["lib.sub.m"] = `export func f() i64 { return 1 }`
			diag := analyze(ctx, "import lib.sub.m\n\ntrig -> m.f() -> out")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should need an alias for two modules with one name", func(ctx SpecContext) {
			sources["a.m"] = `export func f() i64 { return 1 }`
			sources["b.m"] = `export func g() i64 { return 2 }`
			diag := analyze(ctx, "import (a.m b.m)\n\ntrig -> m.f() -> out")
			Expect(diag.String()).To(ContainSubstring("duplicate import"))
			diag = analyze(
				ctx,
				"import (a.m b.m as bm)\n\ntrig -> m.f() -> out\ntrig -> bm.g() -> out",
			)
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should resolve a module's own imports", func(ctx SpecContext) {
			sources["m"] = "import time\n\nexport func f() i64 ns { return time.now() }"
			diag := analyze(ctx, "import m\n\ntrig -> m.f() -> out")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should analyze a module imported twice once", func(ctx SpecContext) {
			sources["d"] = `export func h() i64 { return 1 }`
			sources["a"] = "import d\n\nexport func f() i64 { return d.h() }"
			sources["b"] = "import d\n\nexport func g() i64 { return d.h() }"
			diag := analyze(
				ctx,
				"import (a b)\n\ntrig -> a.f() -> out\ntrig -> b.g() -> out",
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(loads["d"]).To(Equal(1))
		})

		It("Should load a module that fails once", func(ctx SpecContext) {
			sources["d"] = `export func h() i64 { return nope }`
			sources["a"] = "import d\n\nexport func f() i64 { return d.h() }"
			sources["b"] = "import d\n\nexport func g() i64 { return d.h() }"
			diag := analyze(
				ctx,
				"import (a b)\n\ntrig -> a.f() -> out\ntrig -> b.g() -> out",
			)
			Expect(diag.String()).To(ContainSubstring(
				`module "a" does not compile: 1:7 import failed: module "d" does not compile: ` +
					`1:29 undefined symbol: nope`,
			))
			Expect(diag.String()).To(ContainSubstring(`module "b" does not compile`))
			Expect(loads["d"]).To(Equal(1))
		})

		It("Should report an import cycle with its chain", func(ctx SpecContext) {
			sources["a"] = "import b\n\nexport func f() i64 { return b.g() }"
			sources["b"] = "import a\n\nexport func g() i64 { return a.f() }"
			diag := analyze(ctx, "import a\n\ntrig -> a.f() -> out")
			Expect(diag.String()).To(ContainSubstring("import cycle: a -> b -> a"))
		})

		It(
			"Should report a failure beside a cycle as its own",
			func(ctx SpecContext) {
				sources["a"] = "import c\n\nexport func f() i64 { return c.h() }"
				sources["c"] = "import a\n\nexport func h() i64 { return a.f() }"
				sources["b"] = `export func g() i64 { return nope }`
				diag := analyze(
					ctx,
					"import (a b)\n\ntrig -> a.f() -> out\ntrig -> b.g() -> out",
				)
				Expect(diag.String()).To(ContainSubstring("import cycle: a -> c -> a"))
				Expect(
					diag.String(),
				).To(ContainSubstring(`module "b" does not compile`))
			},
		)

		It("Should report a module that does not compile", func(ctx SpecContext) {
			sources["m"] = `export func f() i64 { return nope }`
			diag := analyze(ctx, "import m\n\ntrig -> m.f() -> out")
			Expect(diag.String()).To(ContainSubstring(
				`module "m" does not compile: 1:29 undefined symbol: nope`,
			))
		})

		It("Should report a module that does not parse", func(ctx SpecContext) {
			sources["m"] = `export func f( {`
			diag := analyze(ctx, "import m\n\ntrig -> m.f() -> out")
			Expect(diag.String()).To(ContainSubstring(`module "m" does not compile`))
		})

		It(
			"Should report a module that does not compile once, at the import",
			func(ctx SpecContext) {
				sources["m"] = "export c := 1\n\nexport abc := \"a\"1."
				diag := analyze(ctx, "import m\n\n"+
					"f\"{m.c}\" -> outs\n\nm.abc -> outs\n\ntrig -> m.f() -> out")
				Expect(*diag).To(HaveLen(1), diag.String())
				Expect((*diag)[0].Message).To(Equal(
					`import failed: module "m" does not compile: 3:19 syntax error: ` +
						`mismatched input '<EOF>' ` +
						`expecting {'->', '=>'}`,
				))
				Expect((*diag)[0].Range.Start.Line).To(BeZero())
			},
		)

		It(
			"Should report an unknown module once, at the import",
			func(ctx SpecContext) {
				diag := analyze(ctx, "import nope\n\ntrig -> nope.f() -> out")
				Expect(*diag).To(HaveLen(1), diag.String())
				Expect(
					(*diag)[0].Message,
				).To(Equal(`import failed: unknown module "nope"`))
			},
		)

		Describe("Imported sequences", func() {
			BeforeEach(func() {
				sources["m"] = `export sequence s() { stage a { trig -> out8 } }`
			})

			It("Should start a copy of a module sequence from a top-level flow", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(ctx, "import m\n\ntrig > 0 => m.s()")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(findMember(i.Root, "$m.s_0").Scope.Activations).To(HaveLen(1))
			})

			It(
				"Should run a copy of a module sequence in a stage, not a sibling",
				func(ctx SpecContext) {
					i, diag := analyzeIR(ctx, `
import m

sequence main() {
    stage s { trig -> out8 }
    stage b { trig > 0 => m.s() }
}

trig > 0 => main()
`)
					Expect(diag).To(HaveNoDiagnostics())
					Expect(findTopLevelScope(i, "main").Transitions).To(BeEmpty())
					Expect(findTopLevelScope(i, "m.s").Activations).To(HaveLen(1))
				},
			)

			It("Should key a copy by the module path, not the alias", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(ctx, "import m as mm\n\ntrig > 0 => mm.s()")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(findMember(i.Root, "$m.s_0").Scope.Activations).To(HaveLen(1))
			})

			It(
				"Should not copy a local sequence of the same name",
				func(ctx SpecContext) {
					i, diag := analyzeIR(ctx, `
import m

sequence s() { stage a { trig -> out8 } }

trig > 0 => m.s()
`)
					Expect(diag).To(HaveNoDiagnostics())
					var keys []string
					for _, member := range slices.Concat(i.Root.Strata...) {
						if member.Scope != nil {
							keys = append(keys, member.Scope.Key)
						}
					}
					Expect(keys).To(Equal([]string{"$m.s_0"}))
				},
			)
		})

		Describe("Imported sequences with parameters", func() {
			BeforeEach(func() {
				sources["m"] = `
export sequence set(target chan u8) { stage a { trig -> target } }
export sequence own() { stage a { trig > 0 => set(out8) } }`
			})

			It("Should lower a call from the importer in the importer", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(ctx, "import m\n\ntrig > 0 => m.set(out8)")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(findTopLevelScope(i, "$m.set_0").Activations).To(HaveLen(1))
			})

			It(
				"Should lower a call that the module makes inside the copy of its caller",
				func(
					ctx SpecContext,
				) {
					i, diag := analyzeIR(ctx, "import m\n\ntrig > 0 => m.own()")
					Expect(diag).To(HaveNoDiagnostics())
					own := findMember(i.Root, "$m.own_0").Scope
					Expect(own.Transitions).To(BeEmpty())
					a := findMember(*own, "a").Scope
					Expect(findMember(*a, "$m.set_0").Scope.Steps).To(HaveLen(1))
				},
			)

			It(
				"Should give a call of the module and a call of the importer a copy each",
				func(
					ctx SpecContext,
				) {
					i, diag := analyzeIR(ctx, `
import m

trig > 0 => m.own()
trig > 0 => m.set(out8)
`)
					Expect(diag).To(HaveNoDiagnostics())
					a := findMember(*findMember(i.Root, "$m.own_0").Scope, "a").Scope
					findMember(*a, "$m.set_0")
					findMember(i.Root, "$m.set_1")
				},
			)

			Context("With an error in the sequence", func() {
				const source = "sequence empty() {}\n" +
					"export sequence set(target chan u8) {\n" +
					"    e := empty()\n" +
					"    stage a { trig > 0 => e }\n}\n" +
					"export stage ok() { trig -> out8 }"
				BeforeEach(func() { sources["m"] = source })

				It("Should not compile the module", func(ctx SpecContext) {
					_, diag := analyzeModule(ctx, source)
					Expect(diag.Errors()).To(HaveLen(1), diag.String())
					Expect(diag.Errors()[0].Message).
						To(Equal("empty sequence: sequence 'empty' has no steps"))
				})

				DescribeTable("Should report the error once, at the import",
					func(ctx SpecContext, flow string) {
						diag := analyze(ctx, "import m\n\n"+flow)
						Expect(*diag).To(HaveLen(1), diag.String())
						Expect((*diag)[0].Message).To(Equal(
							`import failed: module "m" does not compile: 3:4 empty ` +
								`sequence: sequence 'empty' has no steps`,
						))
						Expect((*diag)[0].Range.Start.Line).To(BeZero())
					},
					Entry("to an importer that calls the sequence",
						"trig > 0 => m.set(out8)"),
					Entry("to an importer that calls a different member",
						"trig > 0 => m.ok()"),
				)
			})
		})

		Describe("Search", func() {
			It(
				"Should return the paths that start with the term",
				func(ctx SpecContext) {
					loader := text.NewLoader(text.LoaderConfig{
						Paths: func(context.Context) ([]string, error) {
							return []string{"lib.m", "lib.sub.n", "other"}, nil
						},
					})
					modules := MustSucceed(loader.Search(ctx, "lib."))
					Expect(modules).To(HaveLen(2))
					Expect(modules[0].Name).To(Equal("lib.m"))
					Expect(modules[0].Kind).To(Equal(symbol.KindModule))
					Expect(modules[1].Name).To(Equal("lib.sub.n"))
				},
			)

			It("Should return nothing without paths", func(ctx SpecContext) {
				loader := text.NewLoader(text.LoaderConfig{})
				Expect(loader.Search(ctx, "m")).To(BeEmpty())
			})

			It("Should return the error of paths", func(ctx SpecContext) {
				loader := text.NewLoader(text.LoaderConfig{
					Paths: func(context.Context) ([]string, error) {
						return nil, errors.New("cat")
					},
				})
				Expect(loader.Search(ctx, "m")).Error().To(MatchError("cat"))
			})
		})

		It("Should report an unknown module", func(ctx SpecContext) {
			diag := analyze(ctx, "import nope\n\ntrig -> nope.f() -> out")
			Expect(
				diag.String(),
			).To(ContainSubstring(`import failed: unknown module "nope"`))
		})
	})

	Describe("A module variable of another unit", func() {
		analyzeStage := func(ctx context.Context, statement string) diagnostics.Diagnostic {
			GinkgoHelper()
			sources["m"] = `export t := 120s`
			diag := analyze(ctx, "import (m time)\n\nsequence main() {\nd := 1min\n"+
				"twice := m.t * 2\nstage s1 {\n"+statement+"\n}\n}")
			Expect(*diag).To(HaveLen(1), diag.String())
			return (*diag)[0]
		}

		DescribeTable("Should warn when a write of a module variable truncates",
			func(ctx SpecContext, statement string) {
				d := analyzeStage(ctx, statement+"\ntrig -> time.wait(1s) -> out8")
				Expect(d.Code).To(Equal(codes.UnitPrecisionLoss.Code))
			},
			Entry("the variable", `d = m.t`),
			Entry("an assigned calculation", `d = m.t * 2`),
			Entry("a calculation in a flow", `m.t * 2 -> d`),
			Entry("a variable that the module variable sets", `d = twice * 2`),
		)

		It("Should accept a calculation that goes to an input", func(ctx SpecContext) {
			sources["m"] = `export t := 120s`
			diag := analyze(
				ctx,
				"import (m time)\n\ntrig -> time.wait(m.t * 2) -> out8",
			)
			Expect(diag).To(HaveNoDiagnostics())
		})
	})

	Describe("Loaded paths", func() {
		It("Should list every module loaded, at any depth, by path", func(
			ctx SpecContext,
		) {
			sources["d"] = `export func h() i64 { return 1 }`
			sources["a"] = "import d\n\nexport func f() i64 { return d.h() }"
			root := newRoot()
			_, diag := text.Analyze(
				ctx,
				parse("import a\n\ntrig -> a.f() -> out"),
				root,
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(text.LoadedPaths(root)).To(Equal([]string{"a", "d"}))
		})

		It("Should leave out a module that does not compile", func(ctx SpecContext) {
			sources["a"] = `export func f() i64 { return nope }`
			root := newRoot()
			_, diag := text.Analyze(
				ctx,
				parse("import a\n\ntrig -> a.f() -> out"),
				root,
			)
			Expect(diag.Ok()).To(BeFalse())
			Expect(text.LoadedPaths(root)).To(BeEmpty())
		})

		It("Should list nothing for a root with no module resolver", func() {
			Expect(text.LoadedPaths(symbol.NewRoot(chans, nil))).To(BeNil())
		})
	})

	Describe("Failed paths", func() {
		It("Should list every module that did not load, at any depth, by path", func(
			ctx SpecContext,
		) {
			sources["d"] = `export func h() i64 { return nope }`
			sources["a"] = "import d\n\nexport func f() i64 { return d.h() }"
			root := newRoot()
			_, diag := text.Analyze(
				ctx,
				parse("import a\n\ntrig -> a.f() -> out"),
				root,
			)
			Expect(diag.Ok()).To(BeFalse())
			Expect(text.FailedPaths(root)).To(Equal([]string{"a", "d"}))
		})

		It("Should list a path that holds no module", func(ctx SpecContext) {
			root := newRoot()
			_, diag := text.Analyze(
				ctx,
				parse("import missing\n\ntrig -> missing.f() -> out"),
				root,
			)
			Expect(diag.Ok()).To(BeFalse())
			Expect(text.FailedPaths(root)).To(Equal([]string{"missing"}))
		})

		It("Should list nothing for a root with no module resolver", func() {
			Expect(text.FailedPaths(symbol.NewRoot(chans, nil))).To(BeNil())
		})
	})

	Describe("Keys", func() {
		// A loaded module lowers with its import path on every key it owns.
		analyzeAt := func(ctx context.Context, path, source string) ir.IR {
			GinkgoHelper()
			root := newRoot()
			root.Name, root.UserDefined = path, true
			i, diag := text.AnalyzeModule(ctx, parse(source), root)
			Expect(diag).To(HaveNoDiagnostics())
			return i
		}

		It("Should key a function by the module path", func(ctx SpecContext) {
			i := analyzeAt(ctx, "lib.m", `export func f() i64 { return 1 }`)
			Expect(i.Functions).To(HaveLen(1))
			Expect(i.Functions[0].Key).To(Equal("lib.m.f"))
			Expect(i.Functions[0].Symbol).To(Equal(i.Symbols.FindChild("f")))
		})

		It("Should key a call node's type by the module path", func(ctx SpecContext) {
			sources["lib.m"] = `
func f() i64 { return 1 }
export sequence s() { stage a { trig -> f() -> out } }
`
			i, diag := analyzeIR(ctx, "import lib.m\n\ntrig > 0 => m.s()")
			Expect(diag).To(HaveNoDiagnostics())
			nodeTypes := make([]string, 0, len(i.Nodes))
			for _, n := range i.Nodes {
				nodeTypes = append(nodeTypes, n.Type)
			}
			Expect(nodeTypes).To(ContainElement("lib.m.f"))
		})

		It("Should prefix every node key with the module path", func(ctx SpecContext) {
			i := analyzeAt(ctx, "lib.m", `export c := trig + 1`)
			Expect(i.Nodes).ToNot(BeEmpty())
			for _, n := range i.Nodes {
				Expect(n.Key).To(HavePrefix("lib.m."), n.Key)
			}
		})

		It("Should add nothing to a module for its sequences and stages", func(
			ctx SpecContext,
		) {
			i := analyzeAt(ctx, "lib.m", `
export sequence s() { stage a { trig -> out8 } }
export stage t() { trig -> out8 }
`)
			Expect(i.Nodes).To(BeEmpty())
			Expect(i.Root.Strata).To(BeEmpty())
		})

		It("Should key a copy by the module path", func(ctx SpecContext) {
			sources["lib.m"] = `
export sequence s() { stage a { trig > 0 => t() } }
sequence t() { stage b { trig -> out8 } }
`
			i, diag := analyzeIR(ctx, "import lib.m\n\ntrig > 0 => m.s()")
			Expect(diag).To(HaveNoDiagnostics())
			s := findMember(i.Root, "$lib.m.s_0").Scope
			Expect(s.Transitions).To(BeEmpty())
			findMember(*findMember(*s, "a").Scope, "$lib.m.t_0")
		})
	})

	Describe("Link", func() {
		functionKeys := func(i ir.IR) []string {
			keys := make([]string, 0, len(i.Functions))
			for _, f := range i.Functions {
				keys = append(keys, f.Key)
			}
			return keys
		}
		nodeTypes := func(i ir.IR) []string {
			nodeTypes := make([]string, 0, len(i.Nodes))
			for _, n := range i.Nodes {
				nodeTypes = append(nodeTypes, n.Type)
			}
			return nodeTypes
		}

		It("Should link an exported function behind a call node", func(
			ctx SpecContext,
		) {
			sources["m"] = `export func f() i64 { return 1 }`
			i, diag := analyzeIR(ctx, "import m\n\ntrig -> m.f() -> out")
			Expect(diag).To(HaveNoDiagnostics())
			Expect(functionKeys(i)).To(ConsistOf("m.f"))
			Expect(nodeTypes(i)).To(ContainElement("m.f"))
			f := MustBeOK(i.Functions.Find("m.f"))
			Expect(f.Symbol.Root()).ToNot(Equal(i.Symbols))
		})

		It("Should link a function called from a body", func(ctx SpecContext) {
			sources["m"] = `export func f() i64 { return 1 }`
			i, diag := analyzeIR(
				ctx,
				"import m\n\nfunc g() i64 { return m.f() }\n\ntrig -> g() -> out",
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(functionKeys(i)).To(ConsistOf("g", "m.f"))
		})

		It("Should link each module once across importers", func(ctx SpecContext) {
			sources["d"] = `export func h() i64 { return 1 }`
			sources["a"] = "import d\n\nexport func f() i64 { return d.h() }"
			sources["b"] = "import d\n\nexport func g() i64 { return d.h() }"
			i, diag := analyzeIR(
				ctx,
				"import (a b)\n\ntrig -> a.f() -> out\ntrig -> b.g() -> out",
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(functionKeys(i)).To(ConsistOf("a.f", "b.g", "d.h"))
		})

		It("Should link two modules of one name under aliases", func(ctx SpecContext) {
			sources["a.m"] = `export func f() i64 { return 1 }`
			sources["b.m"] = `export func f() i64 { return 2 }`
			i, diag := analyzeIR(
				ctx,
				"import (a.m b.m as bm)\n\ntrig -> m.f() -> out\ntrig -> bm.f() -> out",
			)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(functionKeys(i)).To(ConsistOf("a.m.f", "b.m.f"))
			Expect(nodeTypes(i)).To(ContainElements("a.m.f", "b.m.f"))
		})

		It("Should lower a copy of an exported sequence in the importer", func(
			ctx SpecContext,
		) {
			sources["m"] = `export sequence s() { stage a { trig -> out8 } }`
			i, diag := analyzeIR(ctx, "import m\n\ntrig > 0 => m.s()")
			Expect(diag).To(HaveNoDiagnostics())
			s := findMember(i.Root, "$m.s_0").Scope
			Expect(s.Steps[0].Key()).To(Equal("a"))
			Expect(s.Activations).To(HaveLen(1))
			Expect(scopeNodeRefs(*s.Steps[0].Scope)).
				To(ConsistOf("on_trig_1", "write_out8_0"))
		})

		It("Should give linked members a root stratum of their own", func(
			ctx SpecContext,
		) {
			sources["m"] = `
export func f() i64 { return 1 }
export c := trig + 1
`
			i, diag := analyzeIR(ctx, "import m\n\nfunc g() i64 { return m.f() }")
			Expect(diag).To(HaveNoDiagnostics())
			Expect(i.Root.Strata).ToNot(BeEmpty())
			for _, member := range slices.Concat(i.Root.Strata...) {
				Expect(member.Key()).To(HavePrefix("m."))
			}
		})

		It("Should lower a copy of an exported stage in the importer", func(
			ctx SpecContext,
		) {
			sources["m"] = `export stage t() { trig -> out8 }`
			i, diag := analyzeIR(ctx, "import m\n\ntrig > 0 => m.t()")
			Expect(diag).To(HaveNoDiagnostics())
			t := findTopLevelScope(i, "m.t")
			Expect(t.Activations).To(HaveLen(1))
			var keys []string
			for _, stratum := range t.Strata {
				for _, member := range stratum {
					keys = append(keys, *member.NodeKey)
				}
			}
			Expect(keys).To(ConsistOf("on_trig_1", "write_out8_0"))
		})

		It("Should keep an importer's anonymous activation beside a module's", func(
			ctx SpecContext,
		) {
			sources["m"] = `
export sequence s() { stage a { trig => sequence { stage b { trig -> out8 } } } }
`
			i, diag := analyzeIR(ctx, `
import m

trig > 0 => sequence { stage c { trig -> out8 } }
trig > 0 => m.s()
`)
			Expect(diag).To(HaveNoDiagnostics())
			var anonymous []ir.Scope
			var walk func(s ir.Scope)
			walk = func(s ir.Scope) {
				for _, stratum := range s.Strata {
					for _, m := range stratum {
						if m.Scope != nil {
							walk(*m.Scope)
						}
					}
				}
				for _, m := range s.Steps {
					if m.Scope != nil {
						walk(*m.Scope)
					}
				}
				if strings.Contains(s.Key, ir.AnonymousPrefix) {
					anonymous = append(anonymous, s)
				}
			}
			walk(i.Root)
			Expect(anonymous).To(HaveLen(2))
			for _, s := range anonymous {
				Expect(s.Activations).To(HaveLen(1), s.Key)
			}
			Expect(anonymous[0].Activations[0].On).ToNot(
				Equal(anonymous[1].Activations[0].On),
			)
		})

		It("Should read an exported channel alias as its channel", func(
			ctx SpecContext,
		) {
			sources["m"] = `export b := trig`
			i, diag := analyzeIR(ctx, "import m\n\nm.b -> out8")
			Expect(diag).To(HaveNoDiagnostics())
			Expect(i.Nodes).To(HaveLen(2))
			Expect(i.Nodes[0].Type).To(Equal("on"))
			Expect(i.Nodes[0].Inputs[0].Value).To(Equal(uint32(100)))
		})

		It("Should read an exported expression variable from its node", func(
			ctx SpecContext,
		) {
			sources["m"] = `export c := trig + 1`
			i, diag := analyzeIR(ctx, "import m\n\nm.c -> out8")
			Expect(diag).To(HaveNoDiagnostics())
			var sources []string
			for _, e := range i.Edges {
				if e.Target.Node == "write_out8_0" {
					sources = append(sources, e.Source.Node)
				}
			}
			Expect(sources).To(ConsistOf(HavePrefix("m.var_c")))
		})

		It("Should reject a write to an imported variable", func(ctx SpecContext) {
			sources["m"] = "export b := trig\nexport k := 1"
			diag := analyze(ctx, "import m\n\ntrig -> m.b")
			Expect(diag.String()).To(ContainSubstring(
				"cannot write to 'm.b': it belongs to an imported module",
			))
			diag = analyze(ctx, "import m\n\ntrig > 1 -> select() -> {true: m.b}")
			Expect(diag.String()).To(ContainSubstring(
				"cannot write to 'm.b': it belongs to an imported module",
			))
			diag = analyze(ctx, "import m\n\ntrig -> m.k")
			Expect(diag.String()).To(ContainSubstring(
				"cannot reassign top-level variable 'm.k'",
			))
		})

		It("Should let a module write its own sequence variable", func(
			ctx SpecContext,
		) {
			sources["m"] = `
export sequence s() {
	total u8 $= 0
	stage a { trig -> total }
}`
			diag := analyze(ctx, "import m\n\ntrig > 0 => m.s()")
			Expect(diag).To(HaveNoDiagnostics())
		})

		It("Should read a dependency's expression variable from a module", func(
			ctx SpecContext,
		) {
			sources["b"] = `export c := trig + 1`
			sources["a"] = "import b\n\nexport stage s() { b.c -> out8 }"
			i, diag := analyzeIR(ctx, "import a\n\ntrig > 0 => a.s()")
			Expect(diag).To(HaveNoDiagnostics())
			var sources []string
			for _, e := range i.Edges {
				if e.Target.Node == "write_out8_0" {
					sources = append(sources, e.Source.Node)
				}
			}
			Expect(sources).To(ConsistOf(HavePrefix("b.var_c")))
			Expect(i.Nodes).To(HaveLen(len(set.New(lo.Map(i.Nodes,
				func(n ir.Node, _ int) string { return n.Key })...))))
		})

		It("Should link a module's reassigned variable once", func(ctx SpecContext) {
			sources["m"] = `
export sequence s() {
	k := trig + 1
	stage a { k = trig + 2 }
	stage b { k -> out8 }
}`
			i, diag := analyzeIR(ctx, "import m\n\ntrig > 0 => m.s()")
			Expect(diag).To(HaveNoDiagnostics())
			keys := functionKeys(i)
			Expect(keys).To(HaveLen(len(set.New(keys...))))
		})

		Describe("Imported channel aliases", func() {
			// triggerKeys returns the channel key of each on node that feeds a node
			// of type nodeType.
			triggerKeys := func(i ir.IR, nodeType string) []any {
				GinkgoHelper()
				var keys []any
				for _, n := range i.Nodes {
					if n.Type != nodeType {
						continue
					}
					for _, e := range i.Edges {
						if e.Target.Node != n.Key {
							continue
						}
						src, ok := i.Nodes.Find(e.Source.Node)
						Expect(ok).To(BeTrue(), e.Source.Node)
						if src.Type == "on" {
							keys = append(keys, src.Inputs[0].Value)
						}
					}
				}
				return keys
			}
			BeforeEach(func() {
				sources["m"] = "export c := trig\nexport func f() u8 { return c }"
			})

			It("Should trigger an expression that reads one", func(ctx SpecContext) {
				i, diag := analyzeIR(ctx, "import m\n\nm.c * 2 -> out8")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(triggerKeys(i, "expression_0")).To(ConsistOf(uint32(100)))
			})

			It("Should trigger on its channel, not on a local of its name", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(ctx, "import m\n\nc := out\nm.c * 2 -> out8")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(triggerKeys(i, "expression_1")).To(ConsistOf(uint32(100)))
			})

			It("Should trigger a variable that derives from one", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(ctx, "import m\n\nv := m.c * 2\nv -> out8")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(triggerKeys(i, "expression_1")).To(ConsistOf(uint32(100)))
			})

			It("Should trigger a call to a module function that reads one", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(ctx, "import m\n\nm.f() -> out8")
				Expect(diag).To(HaveNoDiagnostics())
				Expect(triggerKeys(i, "m.f")).To(ConsistOf(uint32(100)))
			})

			It("Should pass one to a channel input", func(ctx SpecContext) {
				i, diag := analyzeIR(ctx, `import m

func read(ch chan u8) u8 { return ch }
read(ch=m.c) -> out8`)
				Expect(diag).To(HaveNoDiagnostics())
				n := MustBeOK(i.Nodes.Find("read_0"))
				Expect(n.Inputs[0].Value).To(Equal(uint32(100)))
				Expect(triggerKeys(i, "read")).To(ConsistOf(uint32(100)))
			})

			It("Should trigger a dispatcher whose derivations read one", func(
				ctx SpecContext,
			) {
				i, diag := analyzeIR(
					ctx,
					"import m\n\nstage {\n\tv := m.c * 2\n\tv = m.c * 3\n}",
				)
				Expect(diag).To(HaveNoDiagnostics())
				var dispType string
				for _, n := range i.Nodes {
					if strings.HasPrefix(n.Type, ir.DispatcherSyntheticPrefix) {
						dispType = n.Type
					}
				}
				Expect(dispType).ToNot(BeEmpty(), "expected a dispatcher node")
				Expect(triggerKeys(i, dispType)).To(ConsistOf(uint32(100)))
			})
		})
	})

	Describe("Module rules", func() {
		It("Should reject export outside a module", func(ctx SpecContext) {
			diag := analyze(ctx, `export func f() i64 { return 1 }`)
			Expect(
				diag.String(),
			).To(ContainSubstring("export is only valid in a module"))
		})

		It("Should reject a top-level flow in a module", func(ctx SpecContext) {
			_, diag := analyzeModule(ctx, "trig -> out")
			Expect(
				diag.String(),
			).To(ContainSubstring("a module cannot have a top-level flow"))
		})

		It("Should reject an authority block in a module", func(ctx SpecContext) {
			_, diag := analyzeModule(ctx, "authority 255")
			Expect(diag.String()).To(
				ContainSubstring("a module cannot have an authority block"),
			)
		})

		It("Should reject a top-level stage with no name in a module", func(
			ctx SpecContext,
		) {
			_, diag := analyzeModule(ctx, "stage {\n    1 -> out\n}")
			Expect(diag.String()).To(
				ContainSubstring("a stage in a module needs a name"),
			)
		})

		It("Should reject an anonymous exported sequence", func(ctx SpecContext) {
			_, diag := analyzeModule(ctx, "export sequence { stage s {} }")
			Expect(diag.String()).To(
				ContainSubstring("an exported declaration needs a name"),
			)
		})

		It("Should mark exported declarations", func(ctx SpecContext) {
			i, diag := analyzeModule(ctx, `
export func f() i64 { return 1 }
func g() i64 { return 2 }
export sequence s() { stage a { trig -> out8 } }
export stage t() { trig -> out8 }
`)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(i.Symbols.FindChild("f").Exported).To(BeTrue())
			Expect(i.Symbols.FindChild("g").Exported).To(BeFalse())
			Expect(i.Symbols.FindChild("s").Exported).To(BeTrue())
			Expect(i.Symbols.FindChild("t").Exported).To(BeTrue())
		})

		It("Should reject an exported stateful variable", func(ctx SpecContext) {
			_, diag := analyzeModule(ctx, "export s $= 1")
			Expect(diag.String()).To(
				ContainSubstring(
					"stateful variables cannot be declared at the top level",
				),
			)
		})

		It("Should export a variable of any kind", func(ctx SpecContext) {
			i, diag := analyzeModule(ctx, `
export a := 1
export b := trig
export c := 1 + 2
`)
			Expect(diag).To(HaveNoDiagnostics())
			for _, name := range []string{"a", "b", "c"} {
				Expect(i.Symbols.FindChild(name).Exported).To(BeTrue(), name)
			}
		})
	})
})
