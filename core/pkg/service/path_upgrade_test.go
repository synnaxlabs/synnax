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
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// statusDescriptions returns the description of each stored status with message.
func statusDescriptions(ctx context.Context, n testutil.Node, message string) []string {
	GinkgoHelper()
	var statuses []status.Status[any]
	Expect(gorp.NewRetrieve[status.Key, status.Status[any]]().
		Where(gorp.Match(func(_ gorp.Context, s *status.Status[any]) (bool, error) {
			return s.Message == message, nil
		})).
		Entries(&statuses).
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
	Expect(gorp.NewRetrieve[arc.Key, arc.Arc]().
		Where(gorp.MatchKeys[arc.Key, arc.Arc](key)).
		Entry(&a).
		Exec(ctx, n.DB)).To(Succeed())
	return [2][]channel.Key{a.Base().Reads, a.Base().Writes}
}

var _ = Describe("Path upgrade", func() {
	const (
		kept     = "Kept a channel name in text"
		repeated = "Chose one of several channels of a name"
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
			MustOpenContext(svctestutil.OpenLayer(ctx, n))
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
			MustOpenContext(svctestutil.OpenLayer(ctx, n))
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
		MustOpenContext(svctestutil.OpenLayer(ctx, n))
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

	It("Should report a bare name of a calculation that reads a channel in a folder "+
		"that Arc cannot read", func(ctx SpecContext) {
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
		MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(expressionOf(ctx, n, stored[2].Key())).To(Equal("return pt * 2"))
		Expect(statusDescriptions(ctx, n, kept)).To(ConsistOf(
			`The text of calculated channel "doubled" reads channel "pt" at line 1, ` +
				`column 8. A bare name now reads only a channel that is not in a ` +
				`folder, but the upgrade did not write the path "Stand A.pt", because ` +
				`Arc cannot read a folder name of the path. Edit the text, or rename ` +
				`a folder of the path, so that the text reads the path.`,
		))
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
		MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("func f() f32 { return rig.pt }"))
		Expect(expressionOf(ctx, n, stored[2].Key())).To(Equal("return rig.pt * 2"))
		Expect(statusDescriptions(ctx, n, repeated)).To(ConsistOf(
			`The text of Arc "text" reads "pt", which more than one channel holds. `+
				`An older Core read any one of them, in no fixed order. The upgrade `+
				`chose "rig.pt", the one with the highest key. The others are `+
				`"plant.pt". To read another, use its path.`,
			`The text of calculated channel "doubled" reads "pt", which more than `+
				`one channel holds. An older Core read any one of them, in no fixed `+
				`order. The upgrade chose "rig.pt", the one with the highest key. The `+
				`others are "plant.pt". To read another, use its path.`,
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
		MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal("import math\nfunc f() f32 { return inf + plant.pt }"))
		Expect(listsOf(ctx, n, arcs[0])).
			To(Equal([2][]channel.Key{{stored[0].Key()}, nil}))
		Expect(folderName(ctx, n, math.Key)).To(Equal("math"))
		Expect(statusDescriptions(ctx, n, kept)).To(ConsistOf(
			`The text of Arc "text" reads channel "inf" at line 2, column 23. A bare ` +
				`name now reads only a channel that is not in a folder, but the ` +
				`upgrade did not write the path "math.inf", because a symbol that ` +
				`the text declares holds the name there, or the path names a member ` +
				`of an imported module. Edit the text, or rename a folder of the ` +
				`path, so that the text reads the path.`,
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
		first := MustSucceed(svctestutil.OpenLayer(ctx, n))
		Expect(first.Close(ctx)).To(Succeed())
		arcs := storeArcs(ctx, n, []string{"func f() f32 { return pt }"}, nil)
		MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("func f() f32 { return pt }"))
	})
})
