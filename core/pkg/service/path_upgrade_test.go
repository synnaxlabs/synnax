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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// storedStandGuard is the stored compile error of a bare "pt" that read
	// "Stand A.pt" before, beside a top-level "pt".
	storedStandGuard = `"pt" read a channel in a folder that Arc cannot read by ` +
		`its path, but a bare name now reads only a channel that is not in a folder`
	// storedGuardHint is the hint of a stored compile error that names no path.
	storedGuardHint = "open it in the editor to see the channel and how to fix it"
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
	return calculation.NewSetAction(calculation.SetPayload{
		Path:  []string{"expression"},
		Value: expression,
	})
}

var _ = Describe("Path upgrade", func() {
	const (
		kept     = "Kept a channel name in text"
		repeated = "Chose one of several channels of a name"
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
		func(ctx SpecContext, place, upgraded string, listed bool) {
			n := testutil.NewNode(ctx)
			f := folder(place)
			stored := storeV062(
				ctx,
				n,
				[]string{"pt"},
				func(cs []channelv1.Channel) { cs[0].Group = &f.Key },
				f,
			)
			m := storeModule(ctx, n, "export func f() f32 { return pt }")
			MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, m)).To(Equal(upgraded))
			var reads []channel.Key
			if listed {
				reads = []channel.Key{stored[0].Key()}
			}
			Expect(listsOf(ctx, n, m)).To(Equal([2][]channel.Key{reads, nil}))
			Expect(statusDescriptions(ctx, n, kept)).To(BeEmpty())
		},
		Entry(
			"a bare name of a channel in a folder, as its path",
			"plant",
			"export func f() f32 { return plant.pt }",
			false,
		),
		Entry(
			"a channel in a folder that Arc cannot read, kept and listed",
			"Stand A",
			"export func f() f32 { return pt }",
			true,
		),
	)

	It("Should keep a bare name of a channel in a folder that Arc cannot read, and "+
		"list the channel in its Arc", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stand := folder("Stand A")
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "out"},
			func(cs []channelv1.Channel) {
				cs[0].Group, cs[1].Group = &stand.Key, &stand.Key
			},
			stand,
		)
		text := "func pass() {v f32} f32 { return v }\npt -> pass() -> out"
		arcs := storeArcs(ctx, n, []string{text}, []string{"{ return pt }"})
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return pt }"))
		Expect(listsOf(ctx, n, arcs[0])).To(Equal([2][]channel.Key{
			{stored[0].Key()},
			{stored[1].Key()},
		}))
		Expect(listsOf(ctx, n, arcs[1])).To(Equal([2][]channel.Key{
			{stored[0].Key()},
			nil,
		}))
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

	Describe(
		"A calculation that reads a channel in a folder that Arc cannot read",
		func() {
			var (
				n      testutil.Node
				l      *service.Layer
				stored []channelv1.Channel
			)
			BeforeEach(func(ctx SpecContext) {
				n = testutil.NewNode(ctx)
				stand := folder("Stand A")
				stored = storeV062(
					ctx,
					n,
					[]string{"pt", "pt", "doubled"},
					func(cs []channelv1.Channel) {
						cs[1].Group = &stand.Key
						cs[2].Expression = "return pt * 2"
					},
					stand,
				)
				l = MustOpenContext(layer.Open(ctx, n))
			})

			It("Should keep its bare name, add the channel to its reads, and fail its "+
				"compile", func(ctx SpecContext) {
				c := calculationOf(ctx, n, l.Calculation, stored[2].Key())
				Expect(c.Expression).To(Equal("return pt * 2"))
				Expect(c.Reads).To(Equal([]channel.Key{stored[1].Key()}))
				Expect(statusDescriptions(ctx, n, kept)).To(ConsistOf(
					`The text of calculated channel "doubled" reads channel "pt" by ` +
						`a bare name at line 1, column 8. A bare name now reads only ` +
						`a channel that is not in a folder. The upgrade did not ` +
						`write the path of the channel in a folder that the text ` +
						`read before, because Arc cannot read a folder name of the ` +
						`path. Calculated channel "doubled" does not compile until ` +
						`its text reads that path. Rename the folder whose name Arc ` +
						`cannot read, then write the new path in the text. Open the ` +
						`text in the editor to see the path.`,
				))
				Expect(statusDescriptions(ctx, n, failed)).To(ConsistOf(SatisfyAll(
					ContainSubstring(storedStandGuard),
					ContainSubstring(storedGuardHint),
					Not(ContainSubstring("Stand A")),
				)))
			})

			DescribeTable("Should refuse an edit that leaves the name bare",
				func(ctx SpecContext, act calculation.Action) {
					Expect(apply(ctx, n, l, stored[2].Key(), act)).To(MatchError(
						SatisfyAll(
							ContainSubstring(storedStandGuard),
							Not(ContainSubstring("Stand A")),
						),
					))
					Expect(calculationOf(ctx, n, l.Calculation, stored[2].Key()).Reads).
						To(Equal([]channel.Key{stored[1].Key()}))
				},
				Entry("an expression edit", setExpression("return pt * 3")),
				Entry("an edit of the operations alone", calculation.NewSetAction(
					calculation.SetPayload{
						Path:  []string{"operations"},
						Value: []calculation.Operation{},
					},
				)),
			)
		},
	)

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
						`Calculated channel "sum" does not compile until its text ` +
							`reads that path. Rename the symbol or the folder that ` +
							`takes the name, then write the path in the text.`,
					),
				))
				Expect(statusDescriptions(ctx, n, repeated)).To(BeEmpty())
				Expect(statusDescriptions(ctx, n, failed)).To(ConsistOf(
					SatisfyAll(
						ContainSubstring(
							`"pt" now reads a channel that is not in a folder, `+
								`but it read a channel in a folder before`,
						),
						Not(ContainSubstring("plant")),
					),
				))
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
			"return pt * flow",
			[]int{1, 2},
			1,
		),
		Entry(
			"of a name kept bare, with no channel of the name that is not in a folder",
			[]string{"pt", "flow", "product"},
			0,
			"return pt * flow",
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
			"out = flow\nreturn 1.0",
			[]int{1, 2},
			1,
		),
	)

	It("Should list a kept channel of an Arc that imports a module, and fail its "+
		"compile", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stand := folder("Stand A")
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt"},
			func(cs []channelv1.Channel) { cs[1].Group = &stand.Key },
			stand,
		)
		storeModule(ctx, n, "export func f() f32 { return 1.0 }")
		text := "import m\nfunc g() f32 { return pt + m.f() }"
		arcs := storeArcs(ctx, n, []string{text}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
		Expect(listsOf(ctx, n, arcs[0])).
			To(Equal([2][]channel.Key{{stored[1].Key()}, nil}))
		Expect(l.Arc.CompileProgram(ctx, arcs[0])).Error().
			To(MatchError(SatisfyAll(
				ContainSubstring(storedStandGuard),
				Not(ContainSubstring("Stand A")),
			)))
	})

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

	It("Should keep a name whose path an imported module names as a member, list its "+
		"channel, and write each other path of the text", func(ctx SpecContext) {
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
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal("import math\nfunc f() f32 { return inf + plant.pt }"))
		Expect(listsOf(ctx, n, arcs[0])).
			To(Equal([2][]channel.Key{{stored[0].Key()}, nil}))
		Expect(folderName(ctx, n, math.Key)).To(Equal("math"))
		Expect(statusDescriptions(ctx, n, kept)).To(ConsistOf(
			`The text of Arc "text" reads channel "inf" by a bare name at line 2, ` +
				`column 23. A bare name now reads only a channel that is not in a ` +
				`folder. The upgrade did not write the path of the channel in a ` +
				`folder that the text read before, because a symbol that the text ` +
				`declares holds the name there, or the path names a member of an ` +
				`imported module. Arc "text" does not compile until its text reads ` +
				`that path. Rename the symbol or the folder that takes the name, ` +
				`then write the path in the text. Open the text in the editor to ` +
				`see the path.`,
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
