// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

var _ = Describe("BareGuard", Ordered, ContinueOnFailure, func() {
	var (
		db     *gorp.DB
		svc    *channel.Service
		groups *group.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		svc, groups = openService(ctx, node)
	})
	folder := func(ctx context.Context, name string) *group.Key {
		GinkgoHelper()
		g := MustSucceed(groups.CreateOrRetrieve(ctx, name, resource.TypeChannel))
		return &g.Key
	}
	create := func(ctx context.Context, name string, g *group.Key) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float64T,
			Virtual:  true,
			Group:    g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	// guarded returns a root whose channel resolver is a BareGuard for the kept
	// channels with keys, and that guard. allowed is the reader of the guard, and
	// hidden hides channel names from the diagnostics of the root.
	guarded := func(
		ctx context.Context,
		allowed func(resource.ID) bool,
		hidden bool,
		keys ...channel.Key,
	) (*symbol.Symbol, *resolver.BareGuard) {
		GinkgoHelper()
		lookups := &resolver.Lookups{}
		guard := MustSucceed(resolver.NewBareGuard(
			ctx,
			svc,
			db,
			lookups,
			resolver.NewChecked(svc, db, lookups),
			nil,
			keys,
			allowed,
		))
		root := symbol.NewRoot(
			guard,
			stl.NewSymbols(),
			symbol.WithChannelNamesHidden(hidden),
		)
		guard.Bind(root)
		return root, guard
	}
	// compileLocated compiles raw against a root that guards the kept channels with
	// keys for the reader allowed, and returns the error of the compile or of the guard
	// check with locate. hidden hides channel names from the root's diagnostics.
	compileLocated := func(
		ctx context.Context,
		allowed func(resource.ID) bool,
		hidden bool,
		raw string,
		locate func(string) []protocol.Range,
		keys ...channel.Key,
	) error {
		GinkgoHelper()
		root, guard := guarded(ctx, allowed, hidden, keys...)
		if _, err := arc.CompileText(ctx, arc.Text{Raw: raw}, root); err != nil {
			return err
		}
		return guard.Check(ctx, locate)
	}
	// compileAs is compileLocated with no locate.
	compileAs := func(
		ctx context.Context,
		allowed func(resource.ID) bool,
		hidden bool,
		raw string,
		keys ...channel.Key,
	) error {
		GinkgoHelper()
		return compileLocated(ctx, allowed, hidden, raw, nil, keys...)
	}
	// compile compiles raw as compileAs does for any reader, with channel names shown.
	compile := func(ctx context.Context, raw string, keys ...channel.Key) error {
		GinkgoHelper()
		return compileAs(ctx, nil, false, raw, keys...)
	}

	// subjectGuarded returns a root whose channel resolver is a BareGuard for the kept
	// channels with keys, over a resolver for a subject that cannot retrieve the folder
	// hidden, and that guard. With stored, the guard reads paths with a resolver that
	// sees every folder, as a stored compile does.
	subjectGuarded := func(
		ctx context.Context,
		hidden group.Key,
		stored bool,
		keys ...channel.Key,
	) (*symbol.Symbol, *resolver.BareGuard) {
		GinkgoHelper()
		subject := func(context.Context) (func(resource.ID) bool, error) {
			return func(id resource.ID) bool {
				return id != group.ResourceID(hidden)
			}, nil
		}
		var paths arc.SymbolResolver
		if stored {
			paths = resolver.New(svc, db)
		}
		guard := MustSucceed(resolver.NewBareGuard(
			ctx,
			svc,
			db,
			&resolver.Lookups{},
			resolver.NewSubject(svc, db, subject),
			paths,
			keys,
			nil,
		))
		root := symbol.NewRoot(guard, stl.NewSymbols())
		guard.Bind(root)
		return root, guard
	}

	Describe("Resolve", func() {
		It(
			"Should read a bare name as the kept channel whose path Arc cannot read",
			func(
				ctx SpecContext,
			) {
				name := UniqueChannelName()
				create(ctx, name, nil)
				kept := create(ctx, name, folder(ctx, "Stand A"))
				root, _ := guarded(ctx, nil, false, kept)
				Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(kept)))
			},
		)

		It("Should read a bare name as the top-level channel when Arc can read the "+
			"path of the kept channel", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			root, _ := guarded(ctx, nil, false, kept)
			Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(top)))
		})

		It("Should leave out a key that no channel holds", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			root, _ := guarded(ctx, nil, false, channel.Key(1<<31))
			Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(top)))
		})

		DescribeTable(
			"Should decide whether Arc can read the path of a kept channel with paths, "+
				"where the resolver of the guard does not see its folder",
			func(
				ctx SpecContext,
				stored bool,
				bound func(top, kept channel.Key) channel.Key,
			) {
				name := UniqueChannelName()
				top := create(ctx, name, nil)
				g := folder(ctx, "plant")
				kept := create(ctx, name, g)
				root, _ := subjectGuarded(ctx, *g, stored, top, kept)
				Expect(root.Resolve(ctx, name)).
					To(HaveField("ID", int(bound(top, kept))))
			},
			Entry(
				"as the top-level channel with the resolver of the stored compile",
				true,
				func(top, _ channel.Key) channel.Key { return top },
			),
			Entry(
				"as the kept channel with the resolver of the guard alone",
				false,
				func(_, kept channel.Key) channel.Key { return kept },
			),
		)
	})

	Describe("CheckChannels", func() {
		// check compiles raw against a root that guards the kept channels with keys,
		// and checks the channels of its functions.
		check := func(ctx context.Context, raw string, keys ...channel.Key) error {
			GinkgoHelper()
			root, guard := guarded(ctx, nil, false, keys...)
			program := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: raw}, root))
			held := make([]types.Channels, 0, len(program.Functions))
			for _, f := range program.Functions {
				held = append(held, f.Channels)
			}
			return guard.CheckChannels(ctx, held)
		}

		It("Should refuse channels that read a kept channel by a bare name where Arc "+
			"cannot read its path", func(ctx SpecContext) {
			name := UniqueChannelName()
			kept := create(ctx, name, folder(ctx, "Stand A"))
			Expect(check(ctx, "func f() f64 { return "+name+" }", kept)).
				To(MatchError(ContainSubstring(
					`"` + name + `" reads channel "Stand A.` + name + `"`,
				)))
		})

		It("Should refuse channels that read the channel of a bare name in place of a "+
			"kept channel of the name", func(ctx SpecContext) {
			name := UniqueChannelName()
			create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(check(ctx, "func f() f64 { return "+name+" }", kept)).
				To(MatchError(ContainSubstring(
					`"` + name + `" now reads a channel that is not in a folder`,
				)))
		})

		It("Should pass channels that read a kept channel by its path", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(check(ctx, "func f() f64 { return plant."+name+" }", kept)).
				To(Succeed())
		})
	})

	Describe("Check", func() {
		DescribeTable(
			"Should refuse a text that reads a kept channel by a bare name where Arc "+
				"cannot read its path",
			func(ctx SpecContext, place, name string, top bool, raw, hint string) {
				if top {
					create(ctx, name, nil)
				}
				kept := create(ctx, name, folder(ctx, place))
				Expect(compile(ctx, raw, kept)).To(MatchError(SatisfyAll(
					ContainSubstring(`"`+name+`" reads channel "`+place+"."+name+`"`),
					ContainSubstring(hint+", then write the path of the channel"),
				)))
			},
			Entry(
				"a folder that Arc cannot read, beside a top-level channel of the name",
				"Stand A",
				"pt_guard_a",
				true,
				"func f() f64 { return pt_guard_a }",
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"a folder that Arc cannot read, with no top-level channel of the name",
				"Stand A",
				"pt_guard_b",
				false,
				"func f() f64 { return pt_guard_b }",
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"a write of a channel in a folder that Arc cannot read",
				"Stand A",
				"pt_guard_c",
				true,
				"func f() { pt_guard_c = 1.0 }",
				`folder "Stand A" cannot be read in Arc yet. rename the folder`,
			),
			Entry(
				"a path that an imported module names as a member",
				"math",
				"inf",
				true,
				"import math\nfunc f() f64 { return inf }",
				"an imported module holds a member at the path. rename the folder "+
					`"math"`,
			),
		)

		DescribeTable(
			"Should refuse a text that reads the channel of a bare name in place of a "+
				"kept channel of the name that it no longer reads",
			func(ctx SpecContext, raw func(name string) string) {
				name := UniqueChannelName()
				create(ctx, name, nil)
				kept := create(ctx, name, folder(ctx, "plant"))
				Expect(compile(ctx, raw(name), kept)).To(MatchError(SatisfyAll(
					ContainSubstring(`"`+name+`" now reads a channel that is not in `+
						`a folder, but it read channel "plant.`+name+`" before`),
					ContainSubstring(`write the path "plant.`+name+`" to read that `+
						`channel. to read the channel that is not in a folder, remove `+
						`"`+name+`" and save a text that builds with no errors. then `+
						`add "`+name+`" again`),
				)))
			},
			Entry("a read", func(name string) string {
				return "func f() f64 { return " + name + " }"
			}),
			Entry("a write", func(name string) string {
				return "func f() { " + name + " = 1.0 }"
			}),
			Entry("a write through a variable", func(name string) string {
				return "func f() {\n\tx := " + name + "\n\tx = 1.0\n}"
			}),
		)

		DescribeTable(
			"Should name only the bare name of a kept channel whose path the reader "+
				"may not see",
			func(
				ctx SpecContext,
				place string,
				top bool,
				refuse func(g *group.Key) func(resource.ID) bool,
				hidden bool,
				raw func(name string) string,
				expected func(name string) string,
			) {
				name := UniqueChannelName()
				if top {
					create(ctx, name, nil)
				}
				g := folder(ctx, place)
				kept := create(ctx, name, g)
				Expect(compileAs(ctx, refuse(g), hidden, raw(name), kept)).To(
					MatchError(SatisfyAll(
						ContainSubstring(expected(name)+"\n  note: open it in the "+
							"editor to see the channel and how to fix it"),
						Not(ContainSubstring(place)),
					)),
				)
			},
			Entry(
				"a folder that Arc cannot read, beside a top-level channel of the name, "+
					"on a root that hides channel names",
				"Stand A",
				true,
				func(*group.Key) func(resource.ID) bool { return nil },
				true,
				func(name string) string { return "func f() f64 { return " + name + " }" },
				func(name string) string {
					return `"` + name + `" read a channel in a folder that Arc ` +
						`cannot read by its path, but a bare name now reads only a ` +
						`channel that is not in a folder`
				},
			),
			Entry(
				"a folder that Arc cannot read, with no top-level channel of the name, "+
					"on a root that hides channel names",
				"Stand A",
				false,
				func(*group.Key) func(resource.ID) bool { return nil },
				true,
				func(name string) string { return "func f() f64 { return " + name + " }" },
				func(name string) string {
					return `"` + name + `" read a channel in a folder that Arc ` +
						`cannot read by its path, but a bare name now reads only a ` +
						`channel that is not in a folder, and no such channel has the ` +
						`name`
				},
			),
			Entry(
				"a folder that the reader may not see",
				"Stand A",
				true,
				func(g *group.Key) func(resource.ID) bool {
					return func(id resource.ID) bool { return id != group.ResourceID(*g) }
				},
				false,
				func(name string) string { return "func f() f64 { return " + name + " }" },
				func(name string) string {
					return `"` + name + `" read a channel in a folder that Arc ` +
						`cannot read by its path, but a bare name now reads only a ` +
						`channel that is not in a folder`
				},
			),
			Entry(
				"a read that moved, on a root that hides channel names",
				"plant",
				true,
				func(*group.Key) func(resource.ID) bool { return nil },
				true,
				func(name string) string { return "func f() f64 { return " + name + " }" },
				func(name string) string {
					return `"` + name + `" now reads a channel that is not in a ` +
						`folder, but it read a channel in a folder before`
				},
			),
			Entry(
				"a read that moved from a folder that the reader may not see",
				"plant",
				true,
				func(g *group.Key) func(resource.ID) bool {
					return func(id resource.ID) bool { return id != group.ResourceID(*g) }
				},
				false,
				func(name string) string { return "func f() f64 { return " + name + " }" },
				func(name string) string {
					return `"` + name + `" now reads a channel that is not in a ` +
						`folder, but it read a channel in a folder before`
				},
			),
		)

		It(
			"Should give the stored text for a path through an imported module that the "+
				"reader may not see",
			func(ctx SpecContext) {
				create(ctx, "nan", nil)
				g := folder(ctx, "math")
				kept := create(ctx, "nan", g)
				refuse := func(id resource.ID) bool { return id != group.ResourceID(*g) }
				Expect(compileAs(
					ctx,
					refuse,
					false,
					"import math\nfunc f() f64 { return nan }",
					kept,
				)).To(MatchError(SatisfyAll(
					ContainSubstring(
						`"nan" read a channel in a folder that Arc cannot read by `+
							`its path, but a bare name now reads only a channel that `+
							`is not in a folder`+"\n  note: open it in the editor to "+
							"see the channel and how to fix it",
					),
					Not(ContainSubstring("an imported module holds")),
					Not(ContainSubstring("math")),
				)))
			},
		)

		It("Should name the path of a kept channel that the reader may see", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			kept := create(ctx, name, folder(ctx, "Stand A"))
			Expect(compileAs(
				ctx,
				func(resource.ID) bool { return true },
				false,
				"func f() f64 { return "+name+" }",
				kept,
			)).To(MatchError(ContainSubstring(
				`"` + name + `" reads channel "Stand A.` + name + `"`,
			)))
		})

		It("Should pass a text that reads the channel of a bare name that is kept "+
			"beside a kept channel of the name in a folder", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(ctx, "func f() f64 { return "+name+" }", kept, top)).
				To(Succeed())
		})

		It("Should pass a text that reads the channel of a bare name that is kept "+
			"beside a kept channel of the name in a folder that only the stored compile "+
			"sees", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			g := folder(ctx, "plant")
			kept := create(ctx, name, g)
			root, guard := subjectGuarded(ctx, *g, true, top, kept)
			MustSucceed(arc.CompileText(
				ctx,
				arc.Text{Raw: "func f() f64 { return " + name + " }"},
				root,
			))
			Expect(guard.Check(ctx, nil)).To(Succeed())
		})

		It("Should pass a text that reads the kept channel by its path and the "+
			"channel of its bare name", func(ctx SpecContext) {
			name := UniqueChannelName()
			create(ctx, name, nil)
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(
				ctx,
				"func f() f64 { return plant."+name+" + "+name+" }",
				kept,
			)).To(Succeed())
		})

		It("Should pass a text that reads the kept channel by its path", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(ctx, "func f() f64 { return plant."+name+" }", kept)).
				To(Succeed())
		})

		It("Should pass a text that reads the kept channel by its path where a "+
			"variable that it declares holds the name of the folder", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			kept := create(ctx, name, folder(ctx, "plant"))
			Expect(compile(
				ctx,
				"func f() f64 {\n\tplant := 2.0\n\treturn plant."+name+" + plant\n}",
				kept,
			)).To(Succeed())
		})

		It("Should pass a text where a variable that it declares takes the bare name",
			func(ctx SpecContext) {
				name := UniqueChannelName()
				kept := create(ctx, name, folder(ctx, "Stand A"))
				Expect(compile(
					ctx,
					"func f() f64 {\n\t"+name+" := 2.0\n\treturn "+name+"\n}",
					kept,
				)).To(Succeed())
			})

		DescribeTable(
			"Should place a diagnostic on each range that locate gives the bare name",
			func(ctx SpecContext, place string, top bool, message string) {
				name := UniqueChannelName()
				if top {
					create(ctx, name, nil)
				}
				kept := create(ctx, name, folder(ctx, place))
				ranges := []protocol.Range{
					{
						Start: protocol.Position{Line: 0, Character: 22},
						End:   protocol.Position{Line: 0, Character: 30},
					},
					{
						Start: protocol.Position{Line: 0, Character: 33},
						End:   protocol.Position{Line: 0, Character: 41},
					},
				}
				var located []string
				err := compileLocated(
					ctx,
					nil,
					false,
					"func f() f64 { return "+name+" + "+name+" }",
					func(n string) []protocol.Range {
						located = append(located, n)
						return ranges
					},
					kept,
				)
				diag := MustBeOk(errors.AsType[*diagnostics.Diagnostics](err))
				Expect(*diag).To(HaveLen(2))
				for i, d := range *diag {
					Expect(d.Range).To(Equal(ranges[i]))
					Expect(d.Message).To(ContainSubstring(`"` + name + `" ` + message))
				}
				Expect(located).To(Equal([]string{name}))
			},
			Entry(
				"a read of a channel whose path Arc cannot read",
				"Stand A",
				false,
				"reads",
			),
			Entry("a read that moved", "plant", true, "now reads"),
		)

		DescribeTable(
			"Should give a diagnostic no position",
			func(ctx SpecContext, locate func(string) []protocol.Range) {
				name := UniqueChannelName()
				kept := create(ctx, name, folder(ctx, "Stand A"))
				err := compileLocated(
					ctx,
					nil,
					false,
					"func f() f64 { return "+name+" }",
					locate,
					kept,
				)
				diag := MustBeOk(errors.AsType[*diagnostics.Diagnostics](err))
				Expect(*diag).To(HaveLen(1))
				Expect((*diag)[0].Range).To(BeZero())
			},
			Entry("with no locate", nil),
			Entry(
				"where locate gives no range",
				func(string) []protocol.Range { return nil },
			),
		)
	})

	Describe("NewBareGuard", func() {
		It("Should record the paths of the kept channels as lookups", func(
			ctx SpecContext,
		) {
			g := folder(ctx, "Stand B")
			kept := create(ctx, UniqueChannelName(), g)
			lookups := &resolver.Lookups{}
			MustSucceed(resolver.NewBareGuard(
				ctx,
				svc,
				db,
				lookups,
				resolver.NewChecked(svc, db, lookups),
				nil,
				[]channel.Key{kept},
				nil,
			))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Rename(ctx, *g, "Stand C")
			})).To(Succeed())
			Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
		})
	})
})
