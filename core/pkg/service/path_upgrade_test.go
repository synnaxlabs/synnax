// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// storedMovedGuard is the stored compile error of a bare "pt" that read a channel
	// in a folder before, beside a top-level "pt".
	storedMovedGuard = `"pt" now reads a channel that is not in a folder, but it ` +
		`read a channel in a folder before`
	// usedAbove is the compile error of a "pt" above a variable of the name.
	usedAbove = "pt is used above its declaration, where it is the channel pt"
	// keptFix is how the warning status of a name that a later symbol takes says to fix
	// the text.
	keptFix = "To use the symbol, declare it above that line. To use the channel, " +
		"rename the symbol, then write the path."
	// keptArcName is what that status says the Arc does until then.
	keptArcName = `Arc "text" does not compile, or it runs without that channel. ` +
		keptFix
)

// statusDescriptions returns the description of each stored status with message.
func statusDescriptions(ctx context.Context, n testutil.Node, message string) []string {
	GinkgoHelper()
	var statuses []status.Status[any]
	Expect(gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]]().
		Where(gorp.Match(func(_ gorp.Context, s *status.Status[any]) (bool, error) {
			return s.Message == message, nil
		})), &statuses).
		Exec(ctx, n.DB)).To(Succeed())
	descriptions := make([]string, len(statuses))
	for i, s := range statuses {
		descriptions[i] = s.Description
	}
	return descriptions
}

// listsOf returns the channels that the stored Arc with key lists as its reads and
// writes.
func listsOf(ctx context.Context, n testutil.Node, key arc.Key) [2][]channel.Key {
	GinkgoHelper()
	var a arc.Arc
	Expect(gorp.BindValue(gorp.NewRetrieve[arc.Key, *arc.Arc]().
		Where(gorp.MatchKeys[arc.Key, *arc.Arc](key)), &a).
		Exec(ctx, n.DB)).To(Succeed())
	return [2][]channel.Key{a.Base().Reads, a.Base().Writes}
}

// apply applies acts to the stored calculation that writes the channel with key.
func apply(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	key channel.Key,
	acts ...calculation.Action,
) error {
	GinkgoHelper()
	c := calculationOf(ctx, n, l.Calculation, key)
	return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := l.Calculation.NewWriter(tx).Apply(ctx, c.Key, acts...)
		return err
	})
}

// setExpression returns the action that sets the expression of a calculation.
func setExpression(expression string) calculation.Action {
	return calculation.NewSetExpressionAction(
		calculation.SetExpressionPayload{Expression: expression},
	)
}

var _ = Describe("Path upgrade", func() {
	const (
		kept     = "Kept a channel name in text"
		repeated = "Chose one of several channels of a name"
		early    = "Used a channel name above a variable of that name"
		failed   = "Failed to compile calculation"
	)

	It("Should write the path of each channel in a folder that a bare name reads",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			plant := folder("plant")
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "doubled"},
				func(cs []channelv1.Channel) {
					cs[0].Group = &plant.Key
					cs[1].Expression = "return pt * 2"
				},
				plant,
			)
			arcs := storeArcs(
				ctx,
				n,
				[]string{"func f() f32 { return pt }"},
				[]string{"{ return pt }"},
			)
			MustOpenContext(layer.Open(ctx, n))
			Expect(
				sourceOf(ctx, n, arcs[0]),
			).To(Equal("func f() f32 { return plant.pt }"))
			Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return plant.pt }"))
			Expect(expressionOf(ctx, n, stored[1].Key())).
				To(Equal("return plant.pt * 2"))
			Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
			Expect(statusDescriptions(ctx, n, repeated)).To(BeEmpty())
		})

	DescribeTable("Should upgrade the text of a module under the module rules",
		func(ctx SpecContext, place, upgraded string) {
			n := testutil.NewNode(ctx)
			f := folder(place)
			storeV062(
				ctx,
				n,
				[]string{"pt"},
				func(cs []channelv1.Channel) { cs[0].Group = &f.Key },
				f,
			)
			m := storeModule(ctx, n, "export func f() f32 { return pt }")
			MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, m)).To(Equal(upgraded))
			Expect(listsOf(ctx, n, m)).To(Equal([2][]channel.Key{}))
			Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
		},
		Entry(
			"a bare name of a channel in a folder, as its path",
			"plant",
			"export func f() f32 { return plant.pt }",
		),
		Entry(
			"a bare name of a channel in a folder with a space, as its path in quotes",
			"Stand A",
			"export func f() f32 { return 'Stand A.pt' }",
		),
	)

	It("Should write in quotes the path of a channel in a folder with a space", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stand := folder("Stand A")
		storeV062(
			ctx,
			n,
			[]string{"pt", "out"},
			func(cs []channelv1.Channel) {
				cs[0].Group, cs[1].Group = &stand.Key, &stand.Key
			},
			stand,
		)
		arcs := storeArcs(
			ctx,
			n,
			[]string{"func pass() {v f32} f32 { return v }\npt -> pass() -> out"},
			[]string{"{ return pt }"},
		)
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(
			"func pass() {v f32} f32 { return v }\n" +
				"'Stand A.pt' -> pass() -> 'Stand A.out'",
		))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return 'Stand A.pt' }"))
		Expect(listsOf(ctx, n, arcs[0])).To(Equal([2][]channel.Key{}))
		Expect(listsOf(ctx, n, arcs[1])).To(Equal([2][]channel.Key{}))
		Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
	})

	It("Should list the channel in a folder that the text of an Arc that does not "+
		"parse reads by a bare name", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		plant := folder("plant")
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt"},
			func(cs []channelv1.Channel) { cs[1].Group = &plant.Key },
			plant,
		)
		text := "func f() f32 { return pt"
		arcs := storeArcs(ctx, n, []string{text}, nil)
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
		Expect(listsOf(ctx, n, arcs[0])).
			To(Equal([2][]channel.Key{{stored[1].Key()}, nil}))
		Expect(statusDescriptions(ctx, n, kept)).To(HaveLen(1))
	})

	It("Should write in quotes the path that a calculation reads, and compile it",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stand := folder("Stand A")
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "pt", "doubled"},
				func(cs []channelv1.Channel) {
					cs[1].Group = &stand.Key
					cs[2].Expression = "return pt * 2"
				},
				stand,
			)
			l := MustOpenContext(layer.Open(ctx, n))
			c := calculationOf(ctx, n, l.Calculation, stored[2].Key())
			Expect(c.Expression).To(Equal("return 'Stand A.pt' * 2"))
			Expect(c.Reads).To(Equal([]channel.Key{stored[1].Key()}))
			Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
			Expect(statusDescriptions(ctx, n, failed)).To(BeEmpty())
		})

	Describe(
		"A calculation whose text holds a local of the name that it reads",
		func() {
			var (
				n      testutil.Node
				l      *service.Layer
				stored []channelv1.Channel
			)
			BeforeEach(func(ctx SpecContext) {
				n = testutil.NewNode(ctx)
				plant := folder("plant")
				stored = storeV062(
					ctx,
					n,
					[]string{"pt", "pt", "sum"},
					func(cs []channelv1.Channel) {
						cs[1].Group = &plant.Key
						cs[2].Expression = "y := pt * 1\npt := y\nreturn y + pt"
					},
					plant,
				)
				l = MustOpenContext(layer.Open(ctx, n))
			})

			It("Should keep its bare name, add the channel to its reads, and fail its "+
				"compile with a channel of the name that is not in a folder", func(
				ctx SpecContext,
			) {
				c := calculationOf(ctx, n, l.Calculation, stored[2].Key())
				Expect(c.Expression).To(Equal("y := pt * 1\npt := y\nreturn y + pt"))
				Expect(c.Reads).To(Equal([]channel.Key{stored[1].Key()}))
				Expect(statusDescriptions(ctx, n, kept)).To(ConsistOf(
					ContainSubstring(
						`Calculated channel "sum" does not compile, or it runs ` +
							`without that channel. ` + keptFix,
					),
				))
				Expect(statusDescriptions(ctx, n, repeated)).To(BeEmpty())
				Expect(statusDescriptions(ctx, n, early)).To(BeEmpty())
				// The calculation graph writes this status after the open, on a
				// goroutine of its own.
				Eventually(statusDescriptions).WithArguments(ctx, n, failed).
					WithTimeout(10 * time.Second).
					Should(ConsistOf(SatisfyAll(
						ContainSubstring(usedAbove),
						Not(ContainSubstring("plant")),
					)))
			})

			It("Should refuse an edit that quotes the bare name, which is another "+
				"channel", func(ctx SpecContext) {
				Expect(apply(
					ctx,
					n,
					l,
					stored[2].Key(),
					setExpression("y := 'pt' * 1\npt := y\nreturn y + pt"),
				)).To(MatchError(ContainSubstring(storedMovedGuard)))
			})

			It("Should take an edit that writes the path, and read the channel by its "+
				"path", func(ctx SpecContext) {
				Expect(apply(
					ctx,
					n,
					l,
					stored[2].Key(),
					setExpression("y := plant.pt * 1\npt := y\nreturn y + pt"),
				)).To(Succeed())
				Expect(calculationOf(ctx, n, l.Calculation, stored[2].Key()).Reads).
					To(Equal([]channel.Key{stored[1].Key()}))
			})
		},
	)

	DescribeTable("Should set the reads of a calculation to the channels that its "+
		"text read before the upgrade, and each channel in a folder that it names bare",
		func(
			ctx SpecContext,
			names []string,
			folded int,
			expression string,
			reads []int,
			warnings int,
		) {
			n := testutil.NewNode(ctx)
			stand := folder("Stand A")
			out := len(names) - 1
			stored := storeV062(
				ctx,
				n,
				names,
				func(cs []channelv1.Channel) {
					cs[folded].Group = &stand.Key
					cs[out].Expression = expression
				},
				stand,
			)
			l := MustOpenContext(layer.Open(ctx, n))
			c := calculationOf(ctx, n, l.Calculation, stored[out].Key())
			Expect(c.Expression).To(Equal(expression))
			keys := make([]channel.Key, len(reads))
			for i, r := range reads {
				keys[i] = stored[r].Key()
			}
			Expect(c.Reads).To(Equal(keys))
			Expect(statusDescriptions(ctx, n, kept)).To(HaveLen(warnings))
		},
		Entry(
			"of a name kept bare, beside a channel of the name that is not in a folder",
			[]string{"pt", "pt", "flow", "product"},
			1,
			"y := pt * flow\npt := y\nreturn y + pt",
			[]int{1, 2},
			1,
		),
		Entry(
			"of a name kept bare, with no channel of the name that is not in a folder",
			[]string{"pt", "flow", "product"},
			0,
			"y := pt * flow\npt := y\nreturn y + pt",
			[]int{0, 1},
			1,
		),
		Entry(
			"of a name that read the channel that is not in a folder",
			[]string{"pt", "pt", "product"},
			0,
			"return pt * 2",
			[]int{1},
			0,
		),
		Entry(
			"of a name kept bare that the text writes",
			[]string{"out", "out", "flow", "product"},
			1,
			"out = flow\nout := 1.0\nreturn out",
			[]int{1, 2},
			1,
		),
	)

	It("Should keep a name in a raw format string that cannot hold its path, and "+
		"refuse a compile that would read the top-level channel of the name", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		rig := folder(`rig "A"`)
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt"},
			func(cs []channelv1.Channel) { cs[1].Group = &rig.Key },
			rig,
		)
		storeModule(ctx, n, "export func f() f32 { return 1.0 }")
		text := "import m\nfunc g() str { return rf\"{pt} {m.f()}\" }\n" +
			"func h() f32 { return pt }"
		arcs := storeArcs(ctx, n, []string{text}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
		Expect(listsOf(ctx, n, arcs[0])).
			To(Equal([2][]channel.Key{{stored[1].Key()}, nil}))
		Expect(statusDescriptions(ctx, n, kept)).To(ConsistOf(
			ContainSubstring("the raw format string around the name cannot hold the "+
				"path"),
			ContainSubstring("the upgrade could not write the path at another place "+
				"that reads the name"),
		))
		Expect(l.Arc.CompileProgram(ctx, arcs[0])).Error().
			To(MatchError(SatisfyAll(
				ContainSubstring(storedMovedGuard),
				Not(ContainSubstring(rig.Name)),
			)))
	})

	DescribeTable(
		"Should keep a name in each function of a graph when one function "+
			"cannot take its path, and refuse the compile beside a top-level channel of "+
			"the name",
		func(ctx SpecContext, place, keeps, message string) {
			n := testutil.NewNode(ctx)
			f := folder(place)
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "pt"},
				func(cs []channelv1.Channel) { cs[1].Group = &f.Key },
				f,
			)
			output := types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}}
			key := storeGraph(ctx, n, ir.Functions{
				{Key: "f", Body: ir.Body{Raw: keeps}, Outputs: output},
				{Key: "g", Body: ir.Body{Raw: "{ return pt }"}, Outputs: output},
			})
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(bodiesOf(ctx, n, key)).To(Equal([]string{keeps, "{ return pt }"}))
			Expect(listsOf(ctx, n, key)).
				To(Equal([2][]channel.Key{{stored[1].Key()}, nil}))
			Expect(statusDescriptions(ctx, n, early)).To(BeEmpty())
			Expect(l.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"in a raw format string",
			`rig "A"`,
			"{\n\tx := rf\"{pt}\"\n\treturn 1.0\n}",
			storedMovedGuard,
		),
		Entry("where a later local takes the name", "plant",
			"{\n\ty := pt\n\tpt := 2.0\n\treturn y\n}", usedAbove),
	)

	DescribeTable(
		"Should keep the channel of an alias whose name a later variable takes",
		func(ctx SpecContext, names []string, src, want string) {
			n := testutil.NewNode(ctx)
			plant := folder("plant")
			last := len(names) - 1
			stored := storeV062(
				ctx,
				n,
				names,
				func(cs []channelv1.Channel) { cs[last].Group = &plant.Key },
				plant,
			)
			key := storeArcs(ctx, n, []string{src}, nil)[0]
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal(want))
			compiled := MustSucceed(l.Arc.CompileProgram(ctx, key))
			Expect(compiled.Program.Nodes).To(ContainElement(
				HaveField("Channels.Read", HaveKey(uint32(stored[last].Key()))),
			))
		},
		Entry("at the top level", []string{"out", "pt"},
			"y := pt\npt := 2.0\ny -> out", "y := plant.pt\npt := 2.0\ny -> out"),
		Entry("at the top level, beside a top-level channel of the name",
			[]string{"out", "pt", "pt"},
			"y := pt\npt := 2.0\ny -> out", "y := plant.pt\npt := 2.0\ny -> out"),
	)

	It("Should keep the channel of an alias in a stage that v0.62 stored", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		plant := folder("plant")
		stored := storeV062(
			ctx,
			n,
			[]string{"out", "trig", "pt"},
			func(cs []channelv1.Channel) { cs[2].Group = &plant.Key },
			plant,
		)
		body := " {\n\tstage a {\n\t\ty := %s\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}\n" +
			"trig => main"
		key := storeArcV062(ctx, n, "sequence main"+fmt.Sprintf(body, "pt"))
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).
			To(Equal("main := sequence" + fmt.Sprintf(body, "plant.pt")))
		compiled := MustSucceed(l.Arc.CompileProgram(ctx, key))
		Expect(compiled.Program.Nodes).To(ContainElement(
			HaveField("Channels.Read", HaveKey(uint32(stored[2].Key()))),
		))
	})

	DescribeTableSubtree("A program with a local of the name of a channel",
		func(store func(context.Context, testutil.Node) arc.Key, program string) {
			var (
				n         testutil.Node
				l         *service.Layer
				key       arc.Key
				pt        channel.Key
				rig       groupv1.Group
				reference = func(path string) string {
					return strings.ReplaceAll(program, "CHANNEL", path)
				}
			)
			open := func(ctx SpecContext, place *groupv1.Group) {
				GinkgoHelper()
				n = testutil.NewNode(ctx)
				rig = folder("rig")
				folders := []groupv1.Group{rig}
				if place != nil {
					folders = append(folders, *place)
				}
				stored := storeV062(
					ctx,
					n,
					[]string{"out", "copy", "trig", "pt"},
					func(cs []channelv1.Channel) {
						cs[0].DataType, cs[1].DataType = telem.Float64T, telem.Float64T
						cs[2].DataType, cs[3].DataType = telem.Uint8T, telem.Float64T
						if place != nil {
							cs[3].Group = &place.Key
						}
					},
					folders...,
				)
				pt = stored[3].Key()
				key = store(ctx, n)
				l = MustOpenContext(layer.Open(ctx, n))
			}

			It(
				"Should keep the local at the upgrade from v0.62",
				func(ctx SpecContext) {
					plant := folder("plant")
					open(ctx, &plant)
					Expect(sourceOf(ctx, n, key)).To(Equal(reference("plant.pt")))
					Expect(listsOf(ctx, n, key)).To(Equal([2][]channel.Key{}))
					Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
					MustSucceed(l.Arc.CompileProgram(ctx, key))
				},
			)

			It("Should keep the local at a rename of the channel", func(
				ctx SpecContext,
			) {
				open(ctx, nil)
				Expect(sourceOf(ctx, n, key)).To(Equal(reference("pt")))
				plan := MustSucceed(l.Tree.PlanRename(
					ctx, n.DB, pt, "renamed", nil, impact.PlanOptions{},
				))
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := l.Tree.ApplyRename(
						ctx, tx, pt, "renamed", nil,
						impact.ApplyOptions{Token: plan.Token},
					)
					return err
				})).To(Succeed())
				Expect(sourceOf(ctx, n, key)).To(Equal(reference("renamed")))
				MustSucceed(l.Arc.CompileProgram(ctx, key))
			})

			It("Should keep the local at a rename of the folder", func(
				ctx SpecContext,
			) {
				plant := folder("plant")
				open(ctx, &plant)
				plan := MustSucceed(l.Tree.PlanRenameGroup(
					ctx, n.DB, plant.Key, "stand", nil, impact.PlanOptions{},
				))
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := l.Tree.ApplyRenameGroup(
						ctx, tx, plant.Key, "stand", nil,
						impact.ApplyOptions{Token: plan.Token},
					)
					return err
				})).To(Succeed())
				Expect(sourceOf(ctx, n, key)).To(Equal(reference("stand.pt")))
				MustSucceed(l.Arc.CompileProgram(ctx, key))
			})

			It("Should keep the local at a move of the channel", func(ctx SpecContext) {
				open(ctx, nil)
				keys := []channel.Key{pt}
				plan := MustSucceed(l.Tree.PlanMove(
					ctx, n.DB, keys, &rig.Key, nil, impact.PlanOptions{},
				))
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := l.Tree.ApplyMove(
						ctx, tx, keys, &rig.Key, nil,
						impact.ApplyOptions{Token: plan.Token},
					)
					return err
				})).To(Succeed())
				Expect(sourceOf(ctx, n, key)).To(Equal(reference("rig.pt")))
				MustSucceed(l.Arc.CompileProgram(ctx, key))
			})
		},
		func() []TableEntry {
			const (
				stage = " {\n\tstage a {\n\t\tpt := 2.0\n\t\tpt -> out\n\t}\n}\n"
				start = "trig => main\nCHANNEL -> copy"
				call  = "trig => main()\nCHANNEL -> copy"
			)
			storeText := func(raw string) func(context.Context, testutil.Node) arc.Key {
				return func(ctx context.Context, n testutil.Node) arc.Key {
					return storeArcs(
						ctx, n, []string{strings.ReplaceAll(raw, "CHANNEL", "pt")}, nil,
					)[0]
				}
			}
			entry := func(description, program string) TableEntry {
				return Entry(description, storeText(program), program)
			}
			return []TableEntry{
				Entry(
					"in a stage of the sequence form of v0.62",
					func(ctx context.Context, n testutil.Node) arc.Key {
						return storeArcV062(
							ctx,
							n,
							"sequence main"+stage+
								strings.ReplaceAll(start, "CHANNEL", "pt"),
						)
					},
					"main := sequence"+stage+start,
				),
				entry(
					"in a stage of a sequence that a variable declares",
					"main := sequence"+stage+start,
				),
				entry(
					"in a stage of a declared sequence",
					"sequence main()"+stage+call,
				),
				entry(
					"in a stage that a variable declares",
					"main := stage {\n\tpt := 2.0\n\tpt -> out\n}\n"+start,
				),
				entry(
					"in a stage of a sequence in a sequence",
					"main := sequence {\n\tinner := sequence {\n\t\tstage a {\n"+
						"\t\t\tpt := 2.0\n\t\t\tpt -> out\n\t\t}\n\t}\n}\n"+start,
				),
				entry(
					"in a stage that a variable of a sequence declares",
					"main := sequence {\n\tinner := stage {\n\t\tpt := 2.0\n"+
						"\t\tpt -> out\n\t}\n}\n"+start,
				),
				entry(
					"as a stage of a sequence that a variable declares",
					"main := sequence {\n\tstage a {\n\t\ttrig => pt\n\t}\n"+
						"\tstage pt {\n\t\t2.0 -> out\n\t}\n}\n"+start,
				),
				entry(
					"as an input of a stage",
					"stage hold(pt f64) {\n\tpt -> out\n}\n"+
						"trig => hold(2.0)\nCHANNEL -> copy",
				),
				entry(
					"as a function that a stage of a variable calls",
					"func pt() {v f64} f64 {\n\treturn v\n}\n"+
						"main := sequence {\n\tstage a {\n\t\tcopy -> pt() -> out\n"+
						"\t}\n}\ntrig => main",
				),
				entry(
					"as a parameter of a function",
					"func double(pt f64) f64 {\n\treturn pt * 2.0\n}\nCHANNEL -> copy",
				),
			}
		}(),
	)

	// v0.62 compiled these texts and never read or wrote the channel either.
	DescribeTable(
		"Should warn for a flow on a name that a later variable takes, beside a "+
			"top-level channel of the name, and refuse the program",
		func(ctx SpecContext, src string) {
			n := testutil.NewNode(ctx)
			plant := folder("plant")
			storeV062(
				ctx,
				n,
				[]string{"out", "pt", "pt"},
				func(cs []channelv1.Channel) {
					cs[2].Group = &plant.Key
					for i := range cs {
						cs[i].DataType = telem.Float64T
					}
				},
				plant,
			)
			key := storeArcs(ctx, n, []string{src}, nil)[0]
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal(src))
			Expect(statusDescriptions(ctx, n, kept)).
				To(ConsistOf(ContainSubstring(keptArcName)))
			Expect(statusDescriptions(ctx, n, early)).To(BeEmpty())
			rck := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(ctx, "driver"))
			Expect(l.Arc.DeployProgram(ctx, key, rck.Key)).Error().
				To(MatchError(ContainSubstring(usedAbove)))
		},
		Entry("a read", "pt -> out\npt := 2.0"),
		Entry("a write", "1.0 -> pt\npt := 2.0"),
	)

	Describe("With the channel of the name at the top level", func() {
		var (
			n  testutil.Node
			pt channel.Key
		)
		BeforeEach(func(ctx SpecContext) {
			n = testutil.NewNode(ctx)
			names := []string{"out", "pt"}
			pt = storeV062(ctx, n, names, func(cs []channelv1.Channel) {
				for i := range cs {
					cs[i].DataType = telem.Float64T
				}
			})[1].Key()
		})
		expectRead := func(ctx SpecContext, l *service.Layer, key arc.Key) {
			GinkgoHelper()
			compiled := MustSucceed(l.Arc.CompileProgram(ctx, key))
			Expect(compiled.Program.Nodes).To(ContainElement(
				HaveField("Channels.Read", HaveKey(uint32(pt))),
			))
		}

		DescribeTable("Should quote the channel of an alias above a variable of "+
			"its name, and read the channel",
			func(ctx SpecContext, src, want string) {
				key := storeArcs(ctx, n, []string{src}, nil)[0]
				l := MustOpenContext(layer.Open(ctx, n))
				Expect(sourceOf(ctx, n, key)).To(Equal(want))
				Expect(statusDescriptions(ctx, n, early)).To(BeEmpty())
				expectRead(ctx, l, key)
			},
			Entry("at the top level",
				"y := pt\npt := 2.0\ny -> out", "y := 'pt'\npt := 2.0\ny -> out"),
			Entry("in a stage",
				"main := sequence {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n"+
					"\t\ty -> out\n\t}\n}",
				"main := sequence {\n\tstage a {\n\t\ty := 'pt'\n\t\tpt := 2.0\n"+
					"\t\ty -> out\n\t}\n}"),
		)

		DescribeTable("Should warn for any other use above a variable of the "+
			"name, and refuse the program to the Driver that starts the Arc",
			func(ctx SpecContext, texts, bodies []string, at string) {
				key := storeArcs(ctx, n, texts, bodies)[0]
				l := MustOpenContext(layer.Open(ctx, n))
				Expect(statusDescriptions(ctx, n, early)).To(ConsistOf(SatisfyAll(
					ContainSubstring(at),
					ContainSubstring("To use the channel, write `'pt'` there."),
				)))
				rck := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(ctx, "driver"))
				Expect(l.Arc.DeployProgram(ctx, key, rck.Key)).Error().
					To(MatchError(ContainSubstring(usedAbove)))
			},
			Entry("a flow", []string{"pt -> out\npt := 2.0"}, nil,
				`The text of Arc "text" uses "pt" at line 1, column 1,`),
			Entry("a function", []string{
				"func f() f64 {\n\ty := pt * 2.0\n\tpt := 2.0\n\treturn y\n}",
			}, nil, `The text of Arc "text" uses "pt" at line 2, column 7,`),
		)

		It("Should warn for a calculation that uses the name above a variable, beside "+
			"another channel in a folder", func(ctx SpecContext) {
			plant := folder("plant")
			storeV062(ctx, n, []string{"flow", "sum"}, func(cs []channelv1.Channel) {
				cs[0].Group = &plant.Key
				cs[1].Expression = "y := pt * 1\npt := y\nreturn y + pt"
			}, plant)
			MustOpenContext(layer.Open(ctx, n))
			Expect(statusDescriptions(ctx, n, early)).To(ConsistOf(ContainSubstring(
				`The text of calculated channel "sum" uses "pt" at line 1, column 6,`,
			)))
		})

		It("Should quote the channel of an alias in an imported v0.62 file", func(
			ctx SpecContext,
		) {
			l := MustOpenContext(layer.Open(ctx, n))
			key := importText(
				ctx, n, l, "arc", "alias", "y := pt\npt := 2.0\ny -> out",
			)
			Expect(sourceOf(ctx, n, key)).
				To(Equal("y := 'pt'\npt := 2.0\ny -> out"))
			expectRead(ctx, l, key)
		})
	})

	DescribeTable(
		"Should warn for a name that a later local keeps bare, and refuse the "+
			"program to the Driver that starts the Arc",
		func(ctx SpecContext, names []string, message string) {
			n := testutil.NewNode(ctx)
			plant := folder("plant")
			last := len(names) - 1
			stored := storeV062(
				ctx,
				n,
				names,
				func(cs []channelv1.Channel) { cs[last].Group = &plant.Key },
				plant,
			)
			src := "func f() f32 {\n\ty := pt * 2\n\tpt := 2.0\n\treturn y\n}"
			key := storeArcs(ctx, n, []string{src}, nil)[0]
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal(src))
			Expect(listsOf(ctx, n, key)).
				To(Equal([2][]channel.Key{{stored[last].Key()}, nil}))
			Expect(statusDescriptions(ctx, n, kept)).
				To(ConsistOf(ContainSubstring(keptArcName)))
			Expect(statusDescriptions(ctx, n, early)).To(BeEmpty())
			// A Driver that starts the task of the Arc takes the program this way.
			rck := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(ctx, "driver"))
			Expect(l.Arc.DeployProgram(ctx, key, rck.Key)).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("with no other channel of the name", []string{"pt"},
			"undefined symbol: pt"),
		Entry("beside a top-level channel of the name", []string{"pt", "pt"},
			usedAbove),
	)

	It("Should warn for a name that channels in other folders also hold", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		plant, rig := folder("plant"), folder("rig")
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt", "doubled"},
			func(cs []channelv1.Channel) {
				cs[0].Group, cs[1].Group = &plant.Key, &rig.Key
				cs[2].Expression = "return pt * 2"
			},
			plant,
			rig,
		)
		arcs := storeArcs(ctx, n, []string{"func f() f32 { return pt }"}, nil)
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("func f() f32 { return rig.pt }"))
		Expect(expressionOf(ctx, n, stored[2].Key())).To(Equal("return rig.pt * 2"))
		Expect(statusDescriptions(ctx, n, repeated)).To(ConsistOf(
			`The text of Arc "text" reads "pt", which 2 channels hold. An older `+
				`Core read any one of them, in no fixed order. The upgrade chose the `+
				`one with the highest key, and the text now reads it by its path. To `+
				`read another, use its path.`,
			`The text of calculated channel "doubled" reads "pt", which 2 channels `+
				`hold. An older Core read any one of them, in no fixed order. The `+
				`upgrade chose the one with the highest key, and the text now reads `+
				`it by its path. To read another, use its path.`,
		))
	})

	It("Should write in quotes a path that an imported module names as a member, and "+
		"compile the text", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		math, plant := folder("math"), folder("plant")
		stored := storeV062(
			ctx,
			n,
			[]string{"inf", "pt"},
			func(cs []channelv1.Channel) {
				cs[0].Group, cs[1].Group = &math.Key, &plant.Key
			},
			math,
			plant,
		)
		arcs := storeArcs(
			ctx,
			n,
			[]string{"import math\nfunc f() f32 { return inf + pt }"},
			nil,
		)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal("import math\nfunc f() f32 { return 'math.inf' + plant.pt }"))
		Expect(folderName(ctx, n, math.Key)).To(Equal("math"))
		Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
		compiled := MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		Expect(compiled.Program.Functions).To(ContainElement(
			HaveField("Channels.Read", SatisfyAll(
				HaveKey(uint32(stored[0].Key())),
				HaveKey(uint32(stored[1].Key())),
			)),
		))
	})

	It("Should not rewrite text again when the Core starts again", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		plant := folder("plant")
		storeV062(
			ctx,
			n,
			[]string{"pt"},
			func(cs []channelv1.Channel) { cs[0].Group = &plant.Key },
			plant,
		)
		first := MustSucceed(layer.Open(ctx, n))
		Expect(first.Close(ctx)).To(Succeed())
		arcs := storeArcs(ctx, n, []string{"func f() f32 { return pt }"}, nil)
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("func f() f32 { return pt }"))
	})
})
