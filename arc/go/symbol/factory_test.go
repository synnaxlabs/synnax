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

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Factories", func() {
	Describe("InternalHostFunc", func() {
		It("Should build a KindFunction symbol flagged Internal and Exec=WASM", func() {
			sym := symbol.InternalHostFunc(
				"channels.read",
				types.Params{{Name: "key", Type: types.U32()}},
				types.Params{{Name: "value", Type: types.F64()}},
			)
			Expect(sym.Name).To(Equal("channels.read"))
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
			Expect(sym.Internal).To(BeTrue())
			Expect(sym.Exec).To(Equal(symbol.ExecWASM))
		})

		It(
			"Should construct the symbol's Type from the given inputs and outputs",
			func() {
				inputs := types.Params{{Name: "key", Type: types.U32()}}
				outputs := types.Params{{Name: "value", Type: types.F64()}}
				sym := symbol.InternalHostFunc("read", inputs, outputs)
				Expect(sym.Type.Kind).To(Equal(types.KindFunction))
				Expect(sym.Type.FunctionProperties.Inputs).To(Equal(inputs))
				Expect(sym.Type.FunctionProperties.Outputs).To(Equal(outputs))
			},
		)

		It("Should accept empty input and output params", func() {
			sym := symbol.InternalHostFunc("noop", nil, nil)
			Expect(sym.Type.FunctionProperties.Inputs).To(BeEmpty())
			Expect(sym.Type.FunctionProperties.Outputs).To(BeEmpty())
		})
	})

	Describe("QualifiedName", func() {
		It("Should prefix the module name for a module member", func() {
			mod := &symbol.Symbol{Name: "math", Kind: symbol.KindModule}
			mod.AddChild(&symbol.Symbol{Name: "avg", Kind: symbol.KindFunction})
			Expect(mod.FindChild("avg").QualifiedName()).To(Equal("math.avg"))
		})

		It(
			"Should return the bare name for a top-level symbol",
			func(bCtx SpecContext) {
				rootScope := symbol.NewRoot(nil, nil)
				sym := MustSucceed(rootScope.Add(
					bCtx,
					symbol.Symbol{
						Name: "x",
						Kind: symbol.KindVariable,
						Type: types.I32(),
					},
				))
				Expect(sym.QualifiedName()).To(Equal("x"))
			},
		)

		It(
			"Should return the bare name when the parent is not a module",
			func(bCtx SpecContext) {
				rootScope := symbol.NewRoot(nil, nil)
				funcScope := MustSucceed(rootScope.Add(
					bCtx,
					symbol.Symbol{Name: "f", Kind: symbol.KindFunction},
				))
				inner := MustSucceed(funcScope.Add(
					bCtx,
					symbol.Symbol{
						Name: "x",
						Kind: symbol.KindVariable,
						Type: types.I32(),
					},
				))
				Expect(inner.QualifiedName()).To(Equal("x"))
			},
		)

		It("Should return the bare name for a symbol with no parent", func() {
			lonely := &symbol.Symbol{Name: "orphan"}
			Expect(lonely.QualifiedName()).To(Equal("orphan"))
		})

		It(
			"Should prefix the path for a member of a user module under analysis",
			func(bCtx SpecContext) {
				rootScope := symbol.NewRoot(nil, nil)
				rootScope.Name, rootScope.UserDefined = "lib.m", true
				sym := MustSucceed(rootScope.Add(
					bCtx,
					symbol.Symbol{Name: "f", Kind: symbol.KindFunction},
				))
				Expect(sym.QualifiedName()).To(Equal("lib.m.f"))
			},
		)
	})

	Describe("AutoImportModules", func() {
		It(
			"Should install a KindModuleAlias child for each module in the ambient prelude",
			func() {
				timeMod := &symbol.Symbol{Name: "time", Kind: symbol.KindModule}
				timeMod.AddChild(
					&symbol.Symbol{
						Name: "now",
						Kind: symbol.KindFunction,
						Type: types.F64(),
					},
				)
				mathMod := &symbol.Symbol{Name: "math", Kind: symbol.KindModule}
				mathMod.AddChild(
					&symbol.Symbol{
						Name: "avg",
						Kind: symbol.KindFunction,
						Type: types.F64(),
					},
				)
				ambient := &symbol.Symbol{Kind: symbol.KindAmbient}
				ambient.AddChild(timeMod)
				ambient.AddChild(mathMod)
				root := symbol.NewRoot(nil, nil)
				ambient.AddChild(root)

				symbol.AutoImportModules(root)

				timeAlias := root.FindChild("time")
				Expect(timeAlias).ToNot(BeNil())
				Expect(timeAlias.Kind).To(Equal(symbol.KindModuleAlias))
				Expect(timeAlias.Target).To(Equal(timeMod))
				mathAlias := root.FindChild("math")
				Expect(mathAlias).ToNot(BeNil())
				Expect(mathAlias.Target).To(Equal(mathMod))
			},
		)

		It("Should be a no-op when the root has no Parent", func() {
			orphan := &symbol.Symbol{Kind: symbol.KindBlock}
			symbol.AutoImportModules(orphan)
			Expect(orphan.Children()).To(BeEmpty())
		})

		It("Should skip non-module children of the ambient prelude", func() {
			ambient := &symbol.Symbol{Kind: symbol.KindAmbient}
			ambient.AddChild(&symbol.Symbol{Name: "value", Kind: symbol.KindVariable})
			ambient.AddChild(&symbol.Symbol{Name: "time", Kind: symbol.KindModule})
			root := symbol.NewRoot(nil, nil)
			ambient.AddChild(root)

			symbol.AutoImportModules(root)

			Expect(root.FindChild("value")).To(BeNil())
			Expect(root.FindChild("time")).ToNot(BeNil())
		})
	})

	Describe("NewRoot", func() {
		It("Should attach ambient globals as siblings of the root", func() {
			channel := &symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			}
			root := symbol.NewRoot(nil, []*symbol.Symbol{channel})
			Expect(root.Parent).ToNot(BeNil())
			Expect(root.Parent.Kind).To(Equal(symbol.KindAmbient))
			Expect(root.Parent.FindChild("sensor")).ToNot(BeNil())
		})

		It(
			"Should shallow-copy each ambient global so callers can reuse them across roots",
			func() {
				original := &symbol.Symbol{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
				}
				root := symbol.NewRoot(nil, []*symbol.Symbol{original})
				attached := root.Parent.FindChild("sensor")
				Expect(attached.Parent).To(Equal(root.Parent))
				Expect(original.Parent).To(BeNil())
			},
		)

		It("Should isolate Parent assignment between concurrent roots", func() {
			shared := &symbol.Symbol{
				Name: "shared",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			}
			rootA := symbol.NewRoot(nil, []*symbol.Symbol{shared})
			rootB := symbol.NewRoot(nil, []*symbol.Symbol{shared})
			attachedA := rootA.Parent.FindChild("shared")
			attachedB := rootB.Parent.FindChild("shared")
			Expect(attachedA).ToNot(BeIdenticalTo(attachedB))
			Expect(attachedA.Parent).To(BeIdenticalTo(rootA.Parent))
			Expect(attachedB.Parent).To(BeIdenticalTo(rootB.Parent))
		})

		It(
			"Should consult the given dynamic resolver on root.Resolve misses",
			func(bCtx SpecContext) {
				resolver := &recordingResolver{}
				root := symbol.NewRoot(resolver, nil)
				Expect(root.Resolve(bCtx, "missing")).Error().
					To(MatchError("undefined symbol: missing"))
				Expect(resolver.resolveCalls).To(Equal(1))
			},
		)
	})
})

var _ = Describe("Value variable predicates", func() {
	// rwChan builds the read+write channel type a bare-channel alias carries.
	rwChan := func(elem types.Type) types.Type {
		t := types.Chan(elem)
		t.ChanDirection = types.ChanDirectionRead | types.ChanDirectionWrite
		return t
	}
	src := 7
	DescribeTable("classify a symbol by kind and data type",
		func(sym symbol.Symbol, valueVar, readWrite, reactive, literal bool) {
			Expect(sym.IsValueVariable()).To(Equal(valueVar))
			Expect(sym.IsChannelReadWrite()).To(Equal(readWrite))
			Expect(sym.IsReactive()).To(Equal(reactive))
			Expect(sym.IsLiteral()).To(Equal(literal))
		},
		Entry("literal := variable",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.I32()},
			true, false, false, true),
		Entry("stateful $= variable",
			symbol.Symbol{Kind: symbol.KindStatefulVariable, Type: types.F64()},
			true, false, false, true),
		Entry(
			"bare-channel read/write alias",
			symbol.Symbol{
				Kind:     symbol.KindVariable,
				Type:     rwChan(types.F32()),
				SourceID: &src,
			},
			true,
			true,
			false,
			false,
		),
		Entry("reactive channel-read variable",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.ReadChan(types.F32())},
			true, false, true, false),
		Entry("chan-typed variable with unset direction classifies as reactive",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.Chan(types.F32())},
			true, false, true, false),
		Entry("stateful bare-channel read/write alias",
			symbol.Symbol{
				Kind: symbol.KindStatefulVariable, Type: rwChan(types.F32()),
				SourceID: &src,
			},
			true, true, false, false),
		Entry(
			"stateful reactive channel-read variable",
			symbol.Symbol{
				Kind: symbol.KindStatefulVariable,
				Type: types.ReadChan(types.F32()),
			},
			true,
			false,
			true,
			false,
		),
		Entry("loop variable is not a value variable",
			symbol.Symbol{Kind: symbol.KindLoopVariable, Type: types.I32()},
			false, false, false, false),
		Entry("channel symbol is not a value variable",
			symbol.Symbol{Kind: symbol.KindChannel, Type: types.Chan(types.F32())},
			false, false, false, false),
		Entry("function symbol is not a value variable",
			symbol.Symbol{Kind: symbol.KindFunction},
			false, false, false, false),
	)
})

type recordingResolver struct {
	resolveCalls int
	searchCalls  int
}

func (r *recordingResolver) Resolve(
	_ context.Context,
	_ string,
) (*symbol.Symbol, error) {
	r.resolveCalls++
	return nil, errors.Wrap(query.ErrNotFound, "not found")
}

func (r *recordingResolver) ResolveKey(
	_ context.Context,
	_ uint32,
) (*symbol.Symbol, error) {
	r.resolveCalls++
	return nil, errors.Wrap(query.ErrNotFound, "not found")
}

func (r *recordingResolver) Search(
	_ context.Context,
	_ string,
) ([]*symbol.Symbol, error) {
	r.searchCalls++
	return nil, nil
}

var _ = Describe("IsComputed", func() {
	src := 7
	DescribeTable("classify a value variable by its initializer",
		func(sym symbol.Symbol, computed bool) {
			Expect(sym.IsComputed()).To(Equal(computed))
		},
		Entry("computed := variable",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.I32()}, true),
		Entry("computed $= variable",
			symbol.Symbol{Kind: symbol.KindStatefulVariable, Type: types.I32()}, true),
		Entry("folded literal",
			symbol.Symbol{
				Kind: symbol.KindVariable, Type: types.I32(), DefaultValue: int32(5),
			}, false),
		Entry("channel alias",
			symbol.Symbol{
				Kind:     symbol.KindVariable,
				Type:     types.Chan(types.F32()),
				SourceID: &src,
			}, false),
		Entry("reactive variable",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.ReadChan(types.F32())},
			false),
		Entry(
			"channel",
			symbol.Symbol{
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			},
			false,
		),
	)

	It(
		"Should not classify a function-body variable as computed",
		func(ctx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			fn := MustSucceed(root.Add(ctx, symbol.Symbol{
				Name: "f",
				Kind: symbol.KindFunction,
				Type: types.Function(types.FunctionProperties{}),
			}))
			v := MustSucceed(fn.Add(ctx, symbol.Symbol{
				Name: "x", Kind: symbol.KindVariable, Type: types.I32(),
			}))
			Expect(v.IsComputed()).To(BeFalse())
		},
	)
})

var _ = Describe("Sequence parameters", func() {
	inputs := types.Params{{Name: "limit", Type: types.F64()}}
	withInputs := func(t types.Type) types.Type {
		t.Inputs = inputs
		return t
	}
	DescribeTable("NamesBodyCopy",
		func(sym symbol.Symbol, names bool) {
			Expect(sym.NamesBodyCopy()).To(Equal(names))
		},
		Entry("a variable with a target",
			symbol.Symbol{
				Kind:   symbol.KindVariable,
				Type:   types.Sequence(),
				Target: &symbol.Symbol{Kind: symbol.KindSequence},
			},
			true),
		Entry("a variable with the type of a sequence and no target",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.Sequence()},
			false),
		Entry("a sequence",
			symbol.Symbol{Kind: symbol.KindSequence, Type: types.Sequence()},
			false),
		Entry("a variable with a value",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.F64()},
			false),
	)

	DescribeTable("IsTemplate",
		func(bCtx SpecContext, source string, nested, template bool) {
			item := MustSucceed(parser.Parse(source)).TopLevelItem(0)
			var ast antlr.ParserRuleContext = item.StageDeclaration()
			kind, t := symbol.KindStage, types.Stage()
			if sequence := item.SequenceDeclaration(); sequence != nil {
				ast, kind, t = sequence, symbol.KindSequence, types.Sequence()
			}
			parent := symbol.NewRoot(nil, nil)
			if nested {
				parent = MustSucceed(parent.Add(bCtx, symbol.Symbol{
					Name: "outer",
					Kind: symbol.KindSequence,
				}))
			}
			sym := MustSucceed(parent.Add(bCtx, symbol.Symbol{
				Name: "main",
				Kind: kind,
				Type: t,
				AST:  ast,
			}))
			Expect(sym.IsTemplate()).To(Equal(template))
		},
		Entry("a named sequence at the top level", "sequence main() {}", false, true),
		Entry("a named stage at the top level", "stage main() {}", false, true),
		Entry("an anonymous sequence at the top level", "sequence {}", false, false),
		Entry("a named sequence inside a sequence", "sequence main() {}", true, false),
		Entry("a named stage inside a sequence", "stage main() {}", true, false),
	)

	DescribeTable(
		"IsSequenceInput",
		func(bCtx SpecContext, parent, kind symbol.Kind, input bool) {
			root := symbol.NewRoot(nil, nil)
			scope := MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "main", Kind: parent}),
			)
			sym := MustSucceed(scope.Add(bCtx, symbol.Symbol{
				Name: "limit", Kind: kind, Type: types.F64(),
			}))
			Expect(sym.IsSequenceInput()).To(Equal(input))
		},
		Entry("an input of a sequence", symbol.KindSequence, symbol.KindInput, true),
		Entry("an input of a stage", symbol.KindStage, symbol.KindInput, true),
		Entry("an input of a function", symbol.KindFunction, symbol.KindInput, false),
		Entry(
			"a variable of a sequence",
			symbol.KindSequence,
			symbol.KindVariable,
			false,
		),
	)

	It("Should not treat a symbol with no parent as a sequence input", func() {
		sym := symbol.Symbol{Kind: symbol.KindInput, Type: types.F64()}
		Expect(sym.IsSequenceInput()).To(BeFalse())
	})

	DescribeTable(
		"IsBodyInput",
		func(bCtx SpecContext, parent symbol.Kind, t types.Type, input bool) {
			root := symbol.NewRoot(nil, nil)
			scope := MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "main", Kind: parent}),
			)
			sym := MustSucceed(scope.Add(bCtx, symbol.Symbol{
				Name: "target", Kind: symbol.KindInput, Type: t,
			}))
			Expect(sym.IsBodyInput()).To(Equal(input))
		},
		Entry("a stage input of a stage", symbol.KindStage, types.Stage(), true),
		Entry(
			"a sequence input of a sequence",
			symbol.KindSequence,
			types.Sequence(),
			true,
		),
		Entry("a value input of a stage", symbol.KindStage, types.F64(), false),
		Entry(
			"a channel input of a stage",
			symbol.KindStage,
			types.Chan(types.F64()),
			false,
		),
		Entry("a stage input of a function", symbol.KindFunction, types.Stage(), false),
	)

	It("Should find a stage or sequence input by name from a scope in its body", func(
		bCtx SpecContext,
	) {
		root := symbol.NewRoot(nil, nil)
		main := MustSucceed(
			root.Add(bCtx, symbol.Symbol{Name: "main", Kind: symbol.KindStage}),
		)
		target := MustSucceed(main.Add(bCtx, symbol.Symbol{
			Name: "target", Kind: symbol.KindInput, Type: types.Stage(),
		}))
		MustSucceed(main.Add(bCtx, symbol.Symbol{
			Name: "limit", Kind: symbol.KindInput, Type: types.F64(),
		}))
		inner := MustSucceed(
			main.Add(bCtx, symbol.Symbol{Name: "inner", Kind: symbol.KindStage}),
		)
		Expect(inner.BodyInput(parser.Name{Head: "target"})).To(BeIdenticalTo(target))
		Expect(inner.BodyInput(parser.Name{Head: "limit"})).To(BeNil())
		Expect(inner.BodyInput(parser.Name{Head: "nope"})).To(BeNil())
		Expect(inner.BodyInput(parser.Name{Head: "target", Quoted: true})).To(BeNil())
		Expect(root.BodyInput(parser.Name{Head: "target"})).To(BeNil())
	})

	It("Should find a stage or sequence input by a second name", func(
		bCtx SpecContext,
	) {
		root := symbol.NewRoot(nil, nil)
		main := MustSucceed(
			root.Add(bCtx, symbol.Symbol{Name: "main", Kind: symbol.KindStage}),
		)
		target := MustSucceed(main.Add(bCtx, symbol.Symbol{
			Name: "target", Kind: symbol.KindInput, Type: types.Stage(),
		}))
		MustSucceed(main.Add(bCtx, symbol.Symbol{
			Name: "t", Kind: symbol.KindVariable, Type: types.Stage(), Origin: target,
		}))
		Expect(main.BodyInput(parser.Name{Head: "t"})).To(BeIdenticalTo(target))
		Expect(main.Resolve(bCtx, "t")).To(BeIdenticalTo(target))
		Expect(main.Resolve(bCtx, "t", symbol.AsDeclared)).To(HaveField("Name", "t"))
	})

	Describe("BodyType", func() {
		var main, fill *symbol.Symbol
		BeforeEach(func(bCtx SpecContext) {
			root := symbol.NewRoot(nil, nil)
			fill = MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "fill", Kind: symbol.KindSequence}),
			)
			main = MustSucceed(
				root.Add(bCtx, symbol.Symbol{Name: "main", Kind: symbol.KindStage}),
			)
			main.BodyTypes = map[string]*symbol.Symbol{"typed": fill, "limit": fill}
		})
		input := func(bCtx SpecContext, name string, t types.Type) *symbol.Symbol {
			return MustSucceed(main.Add(bCtx, symbol.Symbol{
				Name: name, Kind: symbol.KindInput, Type: t,
			}))
		}

		It("Should return what the type of a parameter names", func(bCtx SpecContext) {
			Expect(input(bCtx, "typed", types.Sequence()).BodyType()).
				To(BeIdenticalTo(fill))
		})

		It("Should return nil for a parameter with no type", func(bCtx SpecContext) {
			Expect(input(bCtx, "plain", types.Sequence()).BodyType()).To(BeNil())
		})

		It("Should return nil for a parameter that takes a value", func(
			bCtx SpecContext,
		) {
			Expect(input(bCtx, "limit", types.F64()).BodyType()).To(BeNil())
		})

		It("Should return nil for no symbol", func() {
			var sym *symbol.Symbol
			Expect(sym.BodyType()).To(BeNil())
		})
	})

	Describe("IsMemberList", func() {
		parse := func() parser.IStageDeclarationContext {
			return MustSucceed(parser.Parse(
				"stage main(v sequence { stage s1 }) {}",
			)).TopLevelItem(0).StageDeclaration()
		}

		It("Should be true for the list of members in the type of a parameter", func() {
			list := parse().InputList().AllInput()[0].BodyType().MemberList()
			Expect((&symbol.Symbol{AST: list}).IsMemberList()).To(BeTrue())
		})

		It("Should be false for a stage", func() {
			Expect((&symbol.Symbol{AST: parse()}).IsMemberList()).To(BeFalse())
		})

		It("Should be false for a symbol with no source", func() {
			Expect((&symbol.Symbol{}).IsMemberList()).To(BeFalse())
		})
	})

	Describe("ResolveMember", func() {
		var root *symbol.Symbol
		add := func(bCtx SpecContext, t types.Type) {
			GinkgoHelper()
			root = symbol.NewRoot(nil, nil)
			main := MustSucceed(root.Add(bCtx, symbol.Symbol{
				Name: "main", Kind: symbol.KindSequence, Type: t,
			}))
			MustSucceed(main.Add(bCtx, symbol.Symbol{
				Name: "vent", Kind: symbol.KindStage, Type: types.Stage(),
			}))
		}

		DescribeTable("Should reject a member of a sequence",
			func(bCtx SpecContext, t types.Type) {
				add(bCtx, t)
				Expect(root.ResolveMember(bCtx, "main", "vent")).Error().
					To(MatchError("undefined symbol: main.vent"))
			},
			Entry("with parameters", withInputs(types.Sequence())),
			Entry("with no parameters", types.Sequence()),
		)

		It("Should resolve a sequence with parameters by its bare name", func(
			bCtx SpecContext,
		) {
			add(bCtx, withInputs(types.Sequence()))
			Expect(MustSucceed(root.ResolveMember(bCtx, "main", "")).Name).
				To(Equal("main"))
		})
	})
})
