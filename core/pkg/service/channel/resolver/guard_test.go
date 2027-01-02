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
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

var _ = Describe("BareGuard", Ordered, func() {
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
		if g.Handle != name {
			// No writer gives a folder the handle of a word that Arc reserves.
			g.Handle = name
			Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &g)).
				To(Succeed())
		}
		return &g.Key
	}
	create := func(ctx context.Context, name string, g *group.Key) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:   name,
			DataType: telem.Float64T,
			Virtual:  true,
			Group:    g,
		}
		Create(ctx, db, svc, &ch)
		return ch.Key()
	}
	// namesakes creates a channel at the top and one of the same name in a folder.
	namesakes := func(
		ctx context.Context,
		place string,
	) (name string, top, inFolder channel.Key) {
		GinkgoHelper()
		name = UniqueChannelName()
		return name, create(ctx, name, nil), create(ctx, name, folder(ctx, place))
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
			resolver.NewChecked(svc, db, nil, lookups),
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
	// compile is compileLocated with no locate, for any reader, with channel names
	// shown.
	compile := func(ctx context.Context, raw string, keys ...channel.Key) error {
		GinkgoHelper()
		return compileLocated(ctx, nil, false, raw, nil, keys...)
	}

	// subjectGuarded returns a root whose channel resolver is a BareGuard for the kept
	// channels with keys, over a resolver for a subject that cannot retrieve the folder
	// hidden, and that guard.
	subjectGuarded := func(
		ctx context.Context,
		hidden group.Key,
		keys ...channel.Key,
	) (*symbol.Symbol, *resolver.BareGuard) {
		GinkgoHelper()
		subject := func(context.Context) (func(resource.ID) bool, error) {
			return func(id resource.ID) bool {
				return id != group.ResourceID(hidden)
			}, nil
		}
		guard := MustSucceed(resolver.NewBareGuard(
			ctx,
			svc,
			db,
			&resolver.Lookups{},
			resolver.NewSubject(svc, db, nil, subject),
			keys,
			nil,
		))
		root := symbol.NewRoot(guard, stl.NewSymbols())
		guard.Bind(root)
		return root, guard
	}

	Describe("Resolve", func() {
		DescribeTable("Should read a bare name as the top-level channel, never as a "+
			"kept channel of the name in a folder", func(ctx SpecContext, place string) {
			name, top, kept := namesakes(ctx, place)
			root, _ := guarded(ctx, nil, false, kept)
			Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(top)))
		},
			Entry("in a folder whose path needs no quotes", "plant"),
			Entry("in a folder whose path needs quotes", "if"),
		)

		It("Should leave out a key that no channel holds", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			root, _ := guarded(ctx, nil, false, channel.Key(1<<31))
			Expect(root.Resolve(ctx, name)).To(HaveField("ID", int(top)))
		})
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

		It("Should refuse channels that read the channel of a bare name in place of a "+
			"kept channel of the name", func(ctx SpecContext) {
			name, _, kept := namesakes(ctx, "plant")
			Expect(check(ctx, "func f() f64 { return "+name+" }", kept)).
				To(MatchError(ContainSubstring(
					`"` + name + `" now reads a channel that is not in a folder`,
				)))
		})

		It("Should pass channels that read a kept channel by its path", func(
			ctx SpecContext,
		) {
			name, _, kept := namesakes(ctx, "plant")
			Expect(check(ctx, "func f() f64 { return plant."+name+" }", kept)).
				To(Succeed())
		})
	})

	Describe("Check", func() {
		DescribeTable(
			"Should refuse a text that reads the channel of a bare name in place of a "+
				"kept channel of the name that it no longer reads",
			func(
				ctx SpecContext,
				place string,
				raw func(name string) string,
				text func(name string) string,
			) {
				name, _, kept := namesakes(ctx, place)
				Expect(compile(ctx, raw(name), kept)).To(MatchError(SatisfyAll(
					ContainSubstring(`"`+name+`" now reads a channel that is not in `+
						`a folder, but it read channel "`+place+"."+name+`" before`),
					ContainSubstring(`write `+text(name)+` to read that `+
						`channel. to read the channel that is not in a folder, remove `+
						`"`+name+`" and save a text that builds with no errors. then `+
						`add "`+name+`" again`),
				)))
			},
			Entry("a read", "plant", func(name string) string {
				return "func f() f64 { return " + name + " }"
			}, func(name string) string { return "plant." + name }),
			Entry("a read of a folder whose path needs quotes", "if",
				func(name string) string {
					return "func f() f64 { return " + name + " }"
				}, func(name string) string { return "'if." + name + "'" }),
			Entry("a write", "plant", func(name string) string {
				return "func f() { " + name + " = 1.0 }"
			}, func(name string) string { return "plant." + name }),
			Entry("a write through a variable", "plant", func(name string) string {
				return "func f() {\n\tx := " + name + "\n\tx = 1.0\n}"
			}, func(name string) string { return "plant." + name }),
		)

		DescribeTable(
			"Should name only the bare name of a kept channel whose path the reader "+
				"may not see",
			func(
				ctx SpecContext,
				refuse func(g *group.Key) func(resource.ID) bool,
				hidden bool,
			) {
				name := UniqueChannelName()
				create(ctx, name, nil)
				g := folder(ctx, "plant")
				kept := create(ctx, name, g)
				raw := "func f() f64 { return " + name + " }"
				Expect(compileLocated(ctx, refuse(g), hidden, raw, nil, kept)).To(
					MatchError(SatisfyAll(
						ContainSubstring(`"`+name+`" now reads a channel that is not `+
							`in a folder, but it read a channel in a folder before`+
							"\n  note: open it in the editor to see the channel and "+
							"how to fix it"),
						Not(ContainSubstring("plant")),
					)),
				)
			},
			Entry(
				"on a root that hides channel names",
				func(*group.Key) func(resource.ID) bool { return nil },
				true,
			),
			Entry(
				"in a folder that the reader may not see",
				func(g *group.Key) func(resource.ID) bool {
					return func(id resource.ID) bool { return id != group.ResourceID(*g) }
				},
				false,
			),
		)

		It("Should name the path of a kept channel that the reader may see", func(
			ctx SpecContext,
		) {
			name, _, kept := namesakes(ctx, "stand_a")
			Expect(compileLocated(
				ctx,
				func(resource.ID) bool { return true },
				false,
				"func f() f64 { return "+name+" }",
				nil,
				kept,
			)).To(MatchError(ContainSubstring(
				`it read channel "stand_a.` + name + `" before`,
			)))
		})

		It("Should pass a text that reads the channel of a bare name that is kept "+
			"beside a kept channel of the name in a folder", func(ctx SpecContext) {
			name, top, kept := namesakes(ctx, "plant")
			Expect(compile(ctx, "func f() f64 { return "+name+" }", kept, top)).
				To(Succeed())
		})

		It("Should pass a text that reads the channel of a bare name that is kept "+
			"beside a kept channel of the name in a folder that the resolver of the "+
			"guard does not see", func(ctx SpecContext) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			g := folder(ctx, "plant")
			kept := create(ctx, name, g)
			root, guard := subjectGuarded(ctx, *g, top, kept)
			MustSucceed(arc.CompileText(
				ctx,
				arc.Text{Raw: "func f() f64 { return " + name + " }"},
				root,
			))
			Expect(guard.Check(ctx, nil)).To(Succeed())
		})

		DescribeTable(
			"Should pass a text that reads the kept channel by its path, or not at all",
			func(ctx SpecContext, place string, beside bool, raw func(string) string) {
				name := UniqueChannelName()
				if beside {
					create(ctx, name, nil)
				}
				kept := create(ctx, name, folder(ctx, place))
				Expect(compile(ctx, raw(name), kept)).To(Succeed())
			},
			Entry("by its path", "plant", false, func(name string) string {
				return "func f() f64 { return plant." + name + " }"
			}),
			Entry("beside the channel of its bare name", "plant", true,
				func(name string) string {
					return "func f() f64 { return plant." + name + " + " + name + " }"
				}),
			Entry("where a variable holds the name of the folder", "plant", false,
				func(name string) string {
					return "func f() f64 {\n\tplant := 2.0\n\treturn plant." + name +
						" + plant\n}"
				}),
			Entry("where a variable takes the bare name", "stand_a", false,
				func(name string) string {
					return "func f() f64 {\n\t" + name + " := 2.0\n\treturn " + name +
						"\n}"
				}),
			Entry("where a variable takes the bare name of both", "stand_a", true,
				func(name string) string {
					return "func f() f64 {\n\t" + name + " := 2.0\n\treturn " + name +
						"\n}"
				}),
		)

		It(
			"Should place a diagnostic on each range that locate gives the bare name",
			func(ctx SpecContext) {
				name, _, kept := namesakes(ctx, "plant")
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
				diag := MustBeOK(errors.AsType[*diagnostics.Diagnostics](err))
				Expect(*diag).To(HaveLen(2))
				for i, d := range *diag {
					Expect(d.Range).To(Equal(ranges[i]))
					Expect(d.Message).To(ContainSubstring(`"` + name + `" now reads`))
				}
				Expect(located).To(Equal([]string{name}))
			},
		)

		DescribeTable(
			"Should give a diagnostic no position",
			func(ctx SpecContext, locate func(string) []protocol.Range) {
				name, _, kept := namesakes(ctx, "plant")
				err := compileLocated(
					ctx,
					nil,
					false,
					"func f() f64 { return "+name+" }",
					locate,
					kept,
				)
				diag := MustBeOK(errors.AsType[*diagnostics.Diagnostics](err))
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

	DescribeTable("Refuses", func(ctx SpecContext, keepTop, readKept, refused bool) {
		name := UniqueChannelName()
		kept, top := create(ctx, name, folder(ctx, "stand_r")), create(ctx, name, nil)
		keys := []channel.Key{kept}
		if keepTop {
			keys = append(keys, top)
		}
		read := make(set.Set[channel.Key])
		if readKept {
			read.Add(kept)
		}
		_, guard := guarded(ctx, nil, false, keys...)
		Expect(guard.Refuses(name, top, read)).To(Equal(refused))
		Expect(guard.Refuses(UniqueChannelName(), top, read)).To(BeFalse())
	},
		Entry("Should refuse the name of a kept channel in a folder that reads "+
			"another channel", false, false, true),
		Entry("Should accept a name that reads a kept channel", true, false, false),
		Entry("Should accept the name when the text reads the kept channel by its path",
			false, true, false),
	)

	Describe("NewBareGuard", func() {
		It("Should record the paths of the kept channels as lookups", func(
			ctx SpecContext,
		) {
			g := folder(ctx, "stand_b")
			kept := create(ctx, UniqueChannelName(), g)
			lookups := &resolver.Lookups{}
			MustSucceed(resolver.NewBareGuard(
				ctx,
				svc,
				db,
				lookups,
				resolver.NewChecked(svc, db, nil, lookups),
				[]channel.Key{kept},
				nil,
			))
			Expect(lookups.Unchanged(ctx, db)).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).ChangeHandle(ctx, *g, "stand_c")
			})).To(Succeed())
			Expect(lookups.Unchanged(ctx, db)).To(BeFalse())
		})
	})
})
