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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

// countingResolver counts the lookups that reach a StaticResolver.
type countingResolver struct {
	StaticResolver
	names, keys int
}

func (r *countingResolver) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	r.names++
	return r.StaticResolver.Resolve(ctx, name)
}

func (r *countingResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	r.keys++
	return r.StaticResolver.ResolveKey(ctx, key)
}

func pathChannel(name string, id int) symbol.Symbol {
	return symbol.Symbol{
		Name: name,
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
		ID:   id,
	}
}

var _ = Describe("Paths", func() {
	var (
		channels *countingResolver
		root     *symbol.Symbol
		alias    *symbol.Symbol
	)
	BeforeEach(func(ctx SpecContext) {
		channels = &countingResolver{StaticResolver: StaticResolver{
			pathChannel("stand.pt_01", 1),
			pathChannel("valves.open", 2),
			pathChannel("valves.open.cmd", 3),
			pathChannel("2024", 4),
			pathChannel("other", 2024),
			pathChannel("Stand A.pt", 5),
			pathChannel("stand-b.pt", 6),
		}}
		valves := &symbol.Symbol{Name: "valves", Kind: symbol.KindModule}
		valves.AddChild(
			&symbol.Symbol{Name: "open", Kind: symbol.KindFunction},
			&symbol.Symbol{Name: "limit", Kind: symbol.KindConstant, Type: types.F64()},
		)
		root = symbol.NewRoot(channels, stl.NewSymbols())
		alias = MustSucceed(root.Add(ctx, symbol.Symbol{
			Name:   "valves",
			Kind:   symbol.KindModuleAlias,
			Target: valves,
		}))
		channels.names, channels.keys = 0, 0
	})
	resolve := func(ctx context.Context, n parser.Name) (*symbol.Symbol, error) {
		return root.ResolveName(ctx, n)
	}

	It("Should resolve a bare path to the channel at that path", func(ctx SpecContext) {
		Expect(resolve(ctx, parser.Name{Head: "stand", Tail: "pt_01"})).
			To(HaveField("ID", 1))
	})

	It("Should resolve a module member that no channel path matches", func(
		ctx SpecContext,
	) {
		Expect(resolve(ctx, parser.Name{Head: "valves", Tail: "limit"})).
			To(HaveField("Name", "limit"))
		Expect(alias.Used).To(BeTrue())
	})

	It("Should fail a name that is both a module member and a channel path", func(
		ctx SpecContext,
	) {
		_, err := resolve(ctx, parser.Name{Head: "valves", Tail: "open"})
		Expect(err).To(MatchError("valves.open (module valves)"))
		d := diagnostics.Error(err, nil)
		Expect(d.Code).To(Equal(codes.PathClash.Code))
		Expect(d.Notes).To(ContainElement(HaveField(
			"Message",
			Equal("import the module with `as`, or rename the channel"),
		)))
		Expect(alias.Used).To(BeFalse())
	})

	It("Should resolve a callee as a module member with no channel lookup", func(
		ctx SpecContext,
	) {
		Expect(resolve(ctx, parser.Name{Head: "valves", Tail: "open", Callee: true})).
			To(HaveField("Kind", symbol.KindFunction))
		Expect(channels.names).To(BeZero())
	})

	It("Should resolve three segments under a module only as a channel path", func(
		ctx SpecContext,
	) {
		Expect(resolve(ctx, parser.Name{Head: "valves", Tail: "open.cmd"})).
			To(HaveField("ID", 3))
	})

	It("Should report the missing member of an imported module", func(
		ctx SpecContext,
	) {
		Expect(resolve(ctx, parser.Name{Head: "valves", Tail: "nope"})).Error().
			To(MatchError("undefined symbol: nope"))
	})

	It("Should report that a path with no channel does not exist", func(
		ctx SpecContext,
	) {
		Expect(resolve(ctx, parser.Name{Head: "stand", Tail: "pt_02"})).Error().
			To(MatchError("stand.pt_02 does not exist"))
	})

	It("Should keep the import hint for a module that is not imported", func(
		ctx SpecContext,
	) {
		_, err := resolve(ctx, parser.Name{Head: "math", Tail: "avg"})
		Expect(err).To(MatchError("undefined symbol: math.avg"))
		Expect(diagnostics.Error(err, nil).Notes).To(ContainElement(HaveField(
			"Message",
			ContainSubstring(`module "math" is not imported`),
		)))
	})

	It("Should not let a variable named like the head hide the path", func(
		ctx SpecContext,
	) {
		MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: "stand",
			Kind: symbol.KindVariable,
			Type: types.F64(),
		}))
		Expect(resolve(ctx, parser.Name{Head: "stand", Tail: "pt_01"})).
			To(HaveField("ID", 1))
	})

	Context("With a parameter that takes a sequence", func() {
		var body *symbol.Symbol
		BeforeEach(func(ctx SpecContext) {
			channels.StaticResolver = append(
				channels.StaticResolver,
				pathChannel("hf.shared", 5),
			)
			body = MustSucceed(root.Add(ctx, symbol.Symbol{
				Name: "monitor",
				Kind: symbol.KindStage,
			}))
			MustSucceed(body.Add(ctx, symbol.Symbol{
				Name: "hf",
				Kind: symbol.KindInput,
				Type: types.Sequence(),
			}))
		})

		DescribeTable("Should resolve a member of the parameter to the parameter",
			func(ctx SpecContext, tail string) {
				Expect(body.ResolveName(ctx, parser.Name{Head: "hf", Tail: tail})).
					To(HaveField("Name", "hf"))
			},
			Entry("a member", "s1"),
			Entry("a member of a member", "s1.inner"),
		)

		It(
			"Should fail a member of the parameter that is also a channel path",
			func(ctx SpecContext) {
				_, err := body.ResolveName(ctx, parser.Name{Head: "hf", Tail: "shared"})
				Expect(err).To(MatchError("hf.shared (parameter hf)"))
				d := diagnostics.Error(err, nil)
				Expect(d.Code).To(Equal(codes.PathClash.Code))
				Expect(d.Notes).To(ContainElement(HaveField(
					"Message",
					Equal("rename the parameter, or rename the channel"),
				)))
			},
		)

		Context("With a type", func() {
			stage := func(name string) *symbol.Symbol {
				return &symbol.Symbol{
					Name: name,
					Kind: symbol.KindStage,
					AST: MustSucceed(parser.Parse("stage " + name + " {}")).
						TopLevelItem(0).
						StageDeclaration(),
				}
			}
			named := func() *symbol.Symbol {
				hotfire := &symbol.Symbol{Name: "hotfire", Kind: symbol.KindSequence}
				return hotfire.AddChild(stage("s1"))
			}
			listed := func() *symbol.Symbol {
				decl := MustSucceed(parser.Parse(
					"stage monitor(hf sequence { stage s1 }) {}",
				)).TopLevelItem(0).StageDeclaration()
				list := &symbol.Symbol{
					Kind: symbol.KindSequence,
					AST:  decl.InputList().AllInput()[0].BodyType().MemberList(),
				}
				return list.AddChild(stage("s1"))
			}

			DescribeTable("Should resolve a member that the type has to the parameter",
				func(ctx SpecContext, t func() *symbol.Symbol) {
					body.BodyTypes = map[string]*symbol.Symbol{"hf": t()}
					Expect(body.ResolveName(ctx, parser.Name{Head: "hf", Tail: "s1"})).
						To(HaveField("Name", "hf"))
				},
				Entry("a name", named),
				Entry("a list of members", listed),
			)

			DescribeTable("Should report a member that the type does not have",
				func(ctx SpecContext, t func() *symbol.Symbol, message string) {
					body.BodyTypes = map[string]*symbol.Symbol{"hf": t()}
					_, err := body.ResolveName(
						ctx,
						parser.Name{Head: "hf", Tail: "nope"},
					)
					Expect(err).To(MatchError(message))
					Expect(diagnostics.Error(err, nil).Code).
						To(Equal(codes.ChannelUndefined.Code))
				},
				Entry("a name", named,
					"member 'nope' of sequence 'hotfire' does not exist"),
				Entry("a list of members", listed,
					"member 'nope' of the type of 'hf' does not exist"),
			)
		})
	})

	Context("With a variable that names a copy of a body", func() {
		body := func(name, source string) *symbol.Symbol {
			item := MustSucceed(parser.Parse(source)).TopLevelItem(0)
			if stage := item.StageDeclaration(); stage != nil {
				return &symbol.Symbol{
					Name: name,
					Kind: symbol.KindStage,
					AST:  stage,
				}
			}
			return &symbol.Symbol{
				Name: name,
				Kind: symbol.KindSequence,
				AST:  item.SequenceDeclaration(),
			}
		}
		// holder returns a sequence with the variable v of fill and two parameters.
		holder := func(ctx SpecContext) *symbol.Symbol {
			return body(
				"holder", "sequence holder(kept stage, loose stage) {\nkept\n}",
			).AddChild(
				&symbol.Symbol{
					Name: "kept",
					Kind: symbol.KindInput,
					Type: types.Stage(),
				},
				&symbol.Symbol{
					Name: "loose",
					Kind: symbol.KindInput,
					Type: types.Stage(),
				},
				&symbol.Symbol{
					Name:   "v",
					Kind:   symbol.KindVariable,
					Target: MustSucceed(root.Resolve(ctx, "a")).Target,
				},
			)
		}
		BeforeEach(func(ctx SpecContext) {
			channels.StaticResolver = append(
				channels.StaticResolver,
				pathChannel("a.shared", 5),
				pathChannel("a.pt_01", 6),
			)
			inner := body("inner", "sequence inner {}")
			inner.AddChild(body("low", "stage low {}"))
			open := body("open", "stage open {}")
			open.AddChild(inner)
			fill := body("fill", "sequence fill {}")
			fill.AddChild(
				open,
				body("shared", "stage shared {}"),
				body("stage_0", "stage {}"),
				&symbol.Symbol{Name: "count", Kind: symbol.KindVariable},
			)
			MustSucceed(root.Add(ctx, symbol.Symbol{
				Name:   "a",
				Kind:   symbol.KindVariable,
				Type:   types.Sequence(),
				Target: fill,
			}))
		})

		DescribeTable("Should resolve a member of the body",
			func(ctx SpecContext, tail, name string, kind symbol.Kind) {
				Expect(resolve(ctx, parser.Name{Head: "a", Tail: tail})).To(And(
					HaveField("Name", name),
					HaveField("Kind", kind),
				))
			},
			Entry("a stage", "open", "open", symbol.KindStage),
			Entry("a member of a member", "open.inner", "inner", symbol.KindSequence),
		)

		It(
			"Should fail a name that is both a member of the body and a channel path",
			func(
				ctx SpecContext,
			) {
				_, err := resolve(ctx, parser.Name{Head: "a", Tail: "shared"})
				Expect(err).To(MatchError("a.shared (variable a)"))
				d := diagnostics.Error(err, nil)
				Expect(d.Code).To(Equal(codes.PathClash.Code))
				Expect(d.Notes).To(ContainElement(HaveField(
					"Message",
					Equal("rename the variable, or rename the channel"),
				)))
			},
		)

		It("Should resolve a path that names no member as a channel", func(
			ctx SpecContext,
		) {
			Expect(resolve(ctx, parser.Name{Head: "a", Tail: "pt_01"})).
				To(HaveField("ID", 6))
		})

		DescribeTable("Should report a path that names no stage or sequence",
			func(ctx SpecContext, tail string) {
				Expect(resolve(ctx, parser.Name{Head: "a", Tail: tail})).Error().
					To(MatchError("a." + tail + " does not exist"))
			},
			Entry("a missing member", "nope"),
			Entry("a variable of the body", "count"),
			Entry("a stage with no name", "stage_0"),
			Entry("a missing member of a member", "open.nope"),
		)

		Describe("BodyMembers", func() {
			It("Should return the named stages and sequences of a body", func(
				ctx SpecContext,
			) {
				fill := MustSucceed(root.Resolve(ctx, "a")).Target
				Expect(fill.BodyMembers()).To(HaveExactElements(
					HaveField("Name", "open"),
					HaveField("Name", "shared"),
				))
				Expect(fill.FindChild("open").BodyMembers()).
					To(HaveExactElements(HaveField("Name", "inner")))
			})

			It("Should return no member for a body that holds none", func(
				ctx SpecContext,
			) {
				fill := MustSucceed(root.Resolve(ctx, "a")).Target
				Expect(fill.FindChild("shared").BodyMembers()).To(BeEmpty())
			})

			It("Should return a variable of a body and a parameter with its place, "+
				"and no parameter with no place", func(ctx SpecContext) {
				Expect(holder(ctx).BodyMembers()).To(HaveExactElements(
					HaveField("Name", "kept"),
					HaveField("Name", "v"),
				))
			})
		})

		Describe("BodyMember", func() {
			DescribeTable("Should return the stage or sequence at the path",
				func(ctx SpecContext, path, name string) {
					fill := MustSucceed(root.Resolve(ctx, "a")).Target
					Expect(fill.BodyMember(path)).To(HaveField("Name", name))
				},
				Entry("a member", "open", "open"),
				Entry("a member of a member", "open.inner", "inner"),
				Entry("a member two levels down", "open.inner.low", "low"),
			)

			DescribeTable("Should return nil for a path with no stage or sequence",
				func(ctx SpecContext, path string) {
					fill := MustSucceed(root.Resolve(ctx, "a")).Target
					Expect(fill.BodyMember(path)).To(BeNil())
				},
				Entry("a missing member", "nope"),
				Entry("a missing member of a member", "open.nope"),
				Entry("a variable of the body", "count"),
			)

			DescribeTable("Should return a member of another kind",
				func(ctx SpecContext, path, name string) {
					Expect(holder(ctx).BodyMember(path)).To(HaveField("Name", name))
				},
				Entry("a variable that names a copy", "v", "v"),
				Entry("a parameter with its place", "kept", "kept"),
				Entry("a member of the body of a variable", "v.open.inner", "inner"),
			)

			DescribeTable("Should return nil for a path with no member",
				func(ctx SpecContext, path string) {
					Expect(holder(ctx).BodyMember(path)).To(BeNil())
				},
				Entry("a parameter with no place", "loose"),
				Entry("a missing member of the body of a variable", "v.nope"),
			)
		})

		Describe("StageHolder", func() {
			DescribeTable("Should return the first stage that the path goes into",
				func(ctx SpecContext, path string) {
					fill := MustSucceed(root.Resolve(ctx, "a")).Target
					stage, to := fill.StageHolder(path)
					Expect(stage).To(BeIdenticalTo(fill.FindChild("open")))
					Expect(to).To(Equal("open"))
				},
				Entry("a member of a stage", "open.inner"),
				Entry("a member two levels into a stage", "open.inner.low"),
			)

			It("Should go through a variable to the first stage of its body", func(
				ctx SpecContext,
			) {
				fill := MustSucceed(root.Resolve(ctx, "a")).Target
				stage, to := holder(ctx).StageHolder("v.open.inner")
				Expect(stage).To(BeIdenticalTo(fill.FindChild("open")))
				Expect(to).To(Equal("v.open"))
			})

			It("Should return a body that is a stage with an empty path", func(
				ctx SpecContext,
			) {
				open := MustSucceed(root.Resolve(ctx, "a")).Target.FindChild("open")
				stage, to := open.StageHolder("inner")
				Expect(stage).To(BeIdenticalTo(open))
				Expect(to).To(BeEmpty())
			})

			DescribeTable(
				"Should return no stage",
				func(ctx SpecContext, path string) {
					fill := MustSucceed(root.Resolve(ctx, "a")).Target
					stage, to := fill.StageHolder(path)
					Expect(stage).To(BeNil())
					Expect(to).To(BeEmpty())
				},
				Entry("a step of a sequence", "open"),
				Entry("a missing step of a sequence", "nope.inner"),
				Entry("a name that the stage does not hold", "open.nope"),
				Entry(
					"a name that a member of the stage does not hold",
					"open.inner.nope",
				),
				Entry("no path", ""),
			)

			It(
				"Should return no stage for a name that a stage body does not hold",
				func(ctx SpecContext) {
					open := MustSucceed(root.Resolve(ctx, "a")).Target.FindChild("open")
					stage, to := open.StageHolder("nope")
					Expect(stage).To(BeNil())
					Expect(to).To(BeEmpty())
				},
			)
		})

		Describe("CopyOrigin", func() {
			It(
				"Should return the variable whose copy of a body the variable names",
				func() {
					origin := &symbol.Symbol{Name: "a", Kind: symbol.KindVariable}
					b := &symbol.Symbol{
						Name:   "b",
						Kind:   symbol.KindVariable,
						Origin: origin,
					}
					Expect(b.CopyOrigin()).To(BeIdenticalTo(origin))
				},
			)

			It("Should return a variable that declares its own copy of a body", func() {
				a := &symbol.Symbol{Name: "a", Kind: symbol.KindVariable}
				Expect(a.CopyOrigin()).To(BeIdenticalTo(a))
			})
		})

		Describe("CopiedBody", func() {
			It("Should return the body that a variable names a copy of", func() {
				fill := &symbol.Symbol{Name: "fill", Kind: symbol.KindSequence}
				a := &symbol.Symbol{Name: "a", Kind: symbol.KindVariable, Target: fill}
				Expect(a.CopiedBody()).To(BeIdenticalTo(fill))
			})

			It("Should return the body of the variable that a variable names", func() {
				fill := &symbol.Symbol{Name: "fill", Kind: symbol.KindSequence}
				other := &symbol.Symbol{Name: "other", Kind: symbol.KindSequence}
				a := &symbol.Symbol{Name: "a", Kind: symbol.KindVariable, Target: fill}
				b := &symbol.Symbol{
					Name:   "b",
					Kind:   symbol.KindVariable,
					Target: other,
					Origin: a,
				}
				Expect(b.CopiedBody()).To(BeIdenticalTo(fill))
			})

			It("Should return a stage or sequence that is no variable", func() {
				fill := &symbol.Symbol{Name: "fill", Kind: symbol.KindSequence}
				Expect(fill.CopiedBody()).To(BeIdenticalTo(fill))
			})
		})

		Describe("CopyVariable", func() {
			BeforeEach(func(ctx SpecContext) {
				alias.Target.AddChild(&symbol.Symbol{
					Name:   "tank",
					Kind:   symbol.KindVariable,
					Type:   types.Sequence(),
					Target: MustSucceed(root.Resolve(ctx, "a")).Target,
				})
			})

			DescribeTable("Should return the variable and the rest of the name",
				func(ctx SpecContext, n parser.Name, name, rest string) {
					variable, tail := MustSucceed2(root.CopyVariable(ctx, n))
					Expect(variable).To(HaveField("Name", name))
					Expect(tail).To(Equal(rest))
				},
				Entry("a variable", parser.Name{Head: "a"}, "a", ""),
				Entry("a member of a member of its body",
					parser.Name{Head: "a", Tail: "open.inner"}, "a", "open.inner"),
				Entry("a variable of a module",
					parser.Name{Head: "valves", Tail: "tank"}, "tank", ""),
				Entry("a member of the body of a variable of a module",
					parser.Name{Head: "valves", Tail: "tank.open"}, "tank", "open"),
			)

			DescribeTable("Should return no variable",
				func(ctx SpecContext, n parser.Name) {
					variable, tail := MustSucceed2(root.CopyVariable(ctx, n))
					Expect(variable).To(BeNil())
					Expect(tail).To(BeEmpty())
				},
				Entry("a name that is not declared", parser.Name{Head: "nope"}),
				Entry("a channel path", parser.Name{Head: "stand", Tail: "pt_01"}),
				Entry("a module with no member", parser.Name{Head: "valves"}),
				Entry("a member of a module that names no copy of a body",
					parser.Name{Head: "valves", Tail: "limit"}),
				Entry("a missing member of a module",
					parser.Name{Head: "valves", Tail: "nope"}),
			)

			It("Should return the variable that a second variable names", func(
				ctx SpecContext,
			) {
				a := MustSucceed(root.Resolve(ctx, "a"))
				MustSucceed(root.Add(ctx, symbol.Symbol{
					Name:   "b",
					Kind:   symbol.KindVariable,
					Type:   a.Type,
					Target: a.Target,
					Origin: a,
				}))
				variable, tail := MustSucceed2(
					root.CopyVariable(ctx, parser.Name{Head: "b", Tail: "open"}),
				)
				Expect(variable).To(BeIdenticalTo(a))
				Expect(tail).To(Equal("open"))
			})

			It("Should mark the module of the variable as used", func(ctx SpecContext) {
				MustSucceed2(
					root.CopyVariable(ctx, parser.Name{Head: "valves", Tail: "tank"}),
				)
				Expect(alias.Used).To(BeTrue())
			})

			It("Should not mark the module with no usage tracking", func(
				ctx SpecContext,
			) {
				MustSucceed2(root.CopyVariable(
					ctx,
					parser.Name{Head: "valves", Tail: "tank"},
					symbol.WithoutUsageTracking,
				))
				Expect(alias.Used).To(BeFalse())
			})

			It("Should fail a variable that its module does not export", func(
				ctx SpecContext,
			) {
				lib := &symbol.Symbol{
					Name:        "lib",
					Kind:        symbol.KindModule,
					UserDefined: true,
				}
				lib.AddChild(&symbol.Symbol{
					Name:   "tank",
					Kind:   symbol.KindVariable,
					Type:   types.Sequence(),
					Target: &symbol.Symbol{Kind: symbol.KindSequence},
				})
				MustSucceed(root.Add(ctx, symbol.Symbol{
					Name:   "lib",
					Kind:   symbol.KindModuleAlias,
					Target: lib,
				}))
				_, _, err := root.CopyVariable(
					ctx,
					parser.Name{Head: "lib", Tail: "tank"},
				)
				Expect(err).To(MatchError(`not exported: 'tank' in module "lib"`))
				Expect(diagnostics.Error(err, nil).Code).
					To(Equal(codes.NotExported.Code))
			})
		})
	})

	DescribeTable("CopyVariable from an inner scope",
		func(ctx SpecContext, declared symbol.Symbol, found bool) {
			declared.Name = "a"
			MustSucceed(root.Add(ctx, declared))
			inner := MustSucceed(root.Add(ctx, symbol.Symbol{
				Name: "main",
				Kind: symbol.KindSequence,
			}))
			channels.names = 0
			variable, _ := MustSucceed2(
				inner.CopyVariable(ctx, parser.Name{Head: "a"}),
			)
			if !found {
				Expect(variable).To(BeNil())
				return
			}
			Expect(variable).To(HaveField("Name", "a"))
			Expect(channels.names).To(BeZero())
		},
		Entry("a variable that names a copy of a body",
			symbol.Symbol{
				Kind:   symbol.KindVariable,
				Type:   types.Sequence(),
				Target: &symbol.Symbol{Kind: symbol.KindSequence},
			},
			true),
		Entry("a variable with a value",
			symbol.Symbol{Kind: symbol.KindVariable, Type: types.F64()},
			false),
		Entry("a sequence",
			symbol.Symbol{Kind: symbol.KindSequence, Type: types.Sequence()},
			false),
	)

	It("Should resolve digits as the channel of that name", func(ctx SpecContext) {
		Expect(resolve(ctx, parser.Name{Head: "2024"})).
			To(HaveField("ID", 4))
	})

	Describe("ReadsPath", func() {
		DescribeTable(
			"Should report whether a dotted name reads the channel at its path",
			func(ctx SpecContext, path string, expected bool) {
				Expect(root.ReadsPath(ctx, path)).To(Equal(expected))
				Expect(alias.Used).To(BeFalse())
			},
			Entry("a path that only a channel holds", "stand.pt_01", true),
			Entry("three segments under a module", "valves.open.cmd", true),
			Entry("a path that a module member also holds", "valves.open", false),
			Entry("a module member that no channel holds", "valves.limit", false),
			Entry("a path that no channel holds", "stand.pt_02", false),
			Entry("a path with a segment that Arc cannot lex", "Stand A.pt", false),
			Entry("a dashed segment that the root does not allow", "stand-b.pt", false),
		)

		DescribeTable(
			"Should read the channel at a path whose folder a declared symbol "+
				"names",
			func(ctx SpecContext, kind symbol.Kind) {
				declared := symbol.NewRoot(
					StaticResolver{pathChannel("pump.pt", 7)},
					stl.NewSymbols(),
				)
				MustSucceed(declared.Add(ctx, symbol.Symbol{
					Name: "pump",
					Kind: kind,
					Type: types.F64(),
				}))
				Expect(declared.ReadsPath(ctx, "pump.pt")).To(BeTrue())
			},
			Entry("a variable", symbol.KindVariable),
			Entry("a constant", symbol.KindConstant),
			Entry("a function", symbol.KindFunction),
		)

		It("Should lex the path with the parser config of the root", func(
			ctx SpecContext,
		) {
			dashed := symbol.NewRoot(
				channels,
				stl.NewSymbols(),
				symbol.WithParserConfig(parser.Config{AllowDashedNames: true}),
			)
			Expect(dashed.ReadsPath(ctx, "stand-b.pt")).To(BeTrue())
		})
	})

	Describe("ReadsPathIn", func() {
		DescribeTable(
			"Should report whether a dotted name reads the channel that the given "+
				"resolver holds at its path",
			func(ctx SpecContext, path string, expected bool) {
				stored := StaticResolver{
					pathChannel("plant.x", 8),
					pathChannel("valves.open", 9),
					pathChannel("Stand B.pt", 10),
				}
				Expect(root.ReadsPathIn(ctx, path, stored)).To(Equal(expected))
				Expect(alias.Used).To(BeFalse())
				Expect(channels.names).To(BeZero())
				Expect(root.ResolvedChannels()).To(BeEmpty())
			},
			Entry("a path that only the given resolver holds", "plant.x", true),
			Entry(
				"a path that only the resolver of the root holds",
				"stand.pt_01",
				false,
			),
			Entry("a path that a module member also holds", "valves.open", false),
			Entry("a path with a segment that Arc cannot lex", "Stand B.pt", false),
		)
	})

	DescribeTable(
		"PathHint should say why the root cannot read a dotted name",
		func(path, hint string) { Expect(root.PathHint(path)).To(Equal(hint)) },
		Entry(
			"a folder that Arc cannot lex",
			"Stand A.pt",
			`folder "Stand A" cannot be read in Arc yet. rename the folder`,
		),
		Entry(
			"a channel name that Arc cannot lex",
			"stand.pt 01",
			`channel name "pt 01" cannot be read in Arc yet. rename the channel`,
		),
		Entry(
			"a path that a module member also holds",
			"valves.open",
			`an imported module holds a member at the path. rename the folder "valves"`,
		),
	)

	It("Should find a channel by key through the key lookup only", func(
		ctx SpecContext,
	) {
		Expect(root.ResolveChannelKey(ctx, 2024)).To(HaveField("Name", "other"))
		Expect(channels.keys).To(Equal(1))
		Expect(channels.names).To(BeZero())
	})

	Describe("ResolvedChannels", func() {
		It("Should record the key of a channel by the bare name or path that a lookup "+
			"read", func(ctx SpecContext) {
			MustSucceed(root.Resolve(ctx, "other"))
			MustSucceed(resolve(ctx, parser.Name{Head: "stand", Tail: "pt_01"}))
			Expect(root.ResolvedChannels()).
				To(Equal(map[string]uint32{"other": 2024, "stand.pt_01": 1}))
		})

		It("Should return the record of the root from a nested scope", func(
			ctx SpecContext,
		) {
			fn := MustSucceed(root.Add(ctx, symbol.Symbol{
				Name: "f",
				Kind: symbol.KindFunction,
				Type: types.Function(types.FunctionProperties{}),
			}))
			MustSucceed(fn.Resolve(ctx, "other"))
			Expect(fn.ResolvedChannels()).To(Equal(map[string]uint32{"other": 2024}))
			Expect(root.ResolvedChannels()).To(Equal(map[string]uint32{"other": 2024}))
		})

		It("Should record nothing for a lookup with no usage tracking", func(
			ctx SpecContext,
		) {
			MustSucceed(root.Resolve(ctx, "other", symbol.WithoutUsageTracking))
			Expect(root.ReadsPath(ctx, "stand.pt_01")).To(BeTrue())
			Expect(channels.names).To(Equal(2))
			Expect(root.ResolvedChannels()).To(BeEmpty())
		})

		It("Should record nothing for a declaration that takes the name of a channel",
			func(ctx SpecContext) {
				MustSucceed(root.Add(ctx, symbol.Symbol{
					Name: "other",
					Kind: symbol.KindConstant,
					Type: types.F64(),
				}))
				Expect(root.ResolvedChannels()).To(BeEmpty())
			})

		It("Should record nothing for a lookup by key", func(ctx SpecContext) {
			MustSucceed(root.ResolveChannelKey(ctx, 2024))
			Expect(root.ResolvedChannels()).To(BeEmpty())
		})

		It("Should record nothing for a name that no channel holds", func(
			ctx SpecContext,
		) {
			MustSucceed(resolve(ctx, parser.Name{Head: "valves", Tail: "limit"}))
			Expect(resolve(ctx, parser.Name{Head: "stand", Tail: "pt_02"})).Error().
				To(MatchError("stand.pt_02 does not exist"))
			Expect(root.ResolvedChannels()).To(BeEmpty())
		})

		It("Should return a copy of the record", func(ctx SpecContext) {
			MustSucceed(root.Resolve(ctx, "other"))
			root.ResolvedChannels()["other"] = 7
			Expect(root.ResolvedChannels()).To(Equal(map[string]uint32{"other": 2024}))
		})
	})
})

var _ = Describe("Struct fields", func() {
	var root, decl, variable, pt *symbol.Symbol
	BeforeEach(func(ctx SpecContext) {
		root = symbol.NewRoot(
			StaticResolver{pathChannel("tank_a.vlv", 9)}, stl.NewSymbols(),
		)
		field := types.Chan(types.F64())
		decl = MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: "tank",
			Kind: symbol.KindStruct,
			Type: types.Type{Name: "tank", FunctionProperties: types.FunctionProperties{
				Inputs: types.Params{
					{Name: "pt", Type: field},
					{Name: "vlv", Type: field},
				},
			}},
		}))
		variable = MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: "tank_a", Kind: symbol.KindVariable, Struct: decl,
		}))
		pt = MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: symbol.FieldName(
				"tank_a",
				"pt",
			),
			Kind: symbol.KindVariable,
			Type: field,
		}))
		MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: symbol.FieldName(
				"tank_a",
				"vlv",
			),
			Kind: symbol.KindVariable,
			Type: field,
		}))
	})

	It("Should report only a variable that holds a struct value", func() {
		Expect(variable.HoldsStruct()).To(BeTrue())
		Expect(pt.HoldsStruct()).To(BeFalse())
		Expect(decl.HoldsStruct()).To(BeFalse())
	})

	It("Should report only a field of a struct that a variable holds", func() {
		Expect(pt.IsField()).To(BeTrue())
		Expect(variable.IsField()).To(BeFalse())
		Expect(decl.IsField()).To(BeFalse())
	})

	It("Should give a parameter that holds a struct no slot", func(ctx SpecContext) {
		fn := MustSucceed(root.Add(ctx, symbol.Symbol{
			Name: "f", Kind: symbol.KindFunction,
		}))
		field := MustSucceed(fn.Add(ctx, symbol.Symbol{
			Name: "t.pt", Kind: symbol.KindInput, Type: types.Chan(types.F32()),
		}))
		holder := MustSucceed(fn.Add(ctx, symbol.Symbol{
			Name: "t", Kind: symbol.KindInput, Struct: decl,
		}))
		next := MustSucceed(fn.Add(ctx, symbol.Symbol{
			Name: "x", Kind: symbol.KindInput, Type: types.F32(),
		}))
		Expect(holder.HoldsStruct()).To(BeTrue())
		Expect(holder.Field("pt")).To(BeIdenticalTo(field))
		Expect(field.ID).To(Equal(0))
		Expect(next.ID).To(Equal(1))
	})

	Describe("FlatParams", func() {
		It(
			"Should replace a struct parameter with one parameter for each field",
			func() {
				fields := types.Params{
					{Name: "pt", Type: types.Chan(types.F32())},
					{Name: "limit", Type: types.F32()},
				}
				Expect(symbol.FlatParams(types.Params{
					{Name: "gain", Type: types.F32()},
					{Name: "t", Type: types.Struct("tank", fields)},
					{Name: "trig", Type: types.U8()},
				})).To(Equal(types.Params{
					{Name: "gain", Type: types.F32()},
					{Name: "t.pt", Type: types.Chan(types.F32())},
					{Name: "t.limit", Type: types.F32()},
					{Name: "trig", Type: types.U8()},
				}))
			},
		)

		It("Should not change parameters with no struct", func() {
			params := types.Params{{Name: "gain", Type: types.F32()}}
			Expect(symbol.FlatParams(params)).To(Equal(params))
		})
	})

	It("Should name the variable of a field after the struct variable", func() {
		Expect(symbol.FieldName("tank_a", "pt")).To(Equal("tank_a.pt"))
	})

	It("Should return the variable of a field of a struct variable", func() {
		Expect(variable.Field("pt")).To(BeIdenticalTo(pt))
		Expect(variable.Field("size")).To(BeNil())
		Expect(pt.Field("pt")).To(BeNil())
	})

	It("Should resolve a dotted name to the variable of the field", func(
		ctx SpecContext,
	) {
		Expect(root.ResolveName(ctx, parser.Name{Head: "tank_a", Tail: "pt"})).
			To(BeIdenticalTo(pt))
	})

	It("Should reject a name that is no field of the struct", func(ctx SpecContext) {
		Expect(root.ResolveName(ctx, parser.Name{Head: "tank_a", Tail: "size"})).
			Error().
			To(MatchError(ContainSubstring("struct 'tank' has no field 'size'")))
	})

	It("Should reject a field that is also the path of a channel", func(
		ctx SpecContext,
	) {
		Expect(root.ResolveName(ctx, parser.Name{Head: "tank_a", Tail: "vlv"})).
			Error().To(MatchError(ContainSubstring("tank_a.vlv (variable tank_a)")))
	})
})
