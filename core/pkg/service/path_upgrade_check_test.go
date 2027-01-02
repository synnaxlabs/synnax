// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// movedGuard returns a matcher for the stored text of a compile whose bare name name
// reads a top-level channel in place of a kept channel in a folder. The text names none
// of absent.
func movedGuard(name string, absent ...string) OmegaMatcher {
	matchers := make([]OmegaMatcher, 0, 2+len(absent))
	matchers = append(matchers,
		ContainSubstring(
			"%q now reads a channel that is not in a folder, but it read a channel in "+
				"a folder before",
			name,
		),
		ContainSubstring("open it in the editor to see the channel and how to fix it"),
	)
	for _, a := range absent {
		matchers = append(matchers, Not(ContainSubstring(a)))
	}
	return SatisfyAll(matchers...)
}

// expectKept expects the upgrade on n to report count bare names that it kept in text,
// with no path and none of absent.
func expectKept(ctx SpecContext, n testutil.Node, count int, absent string) {
	GinkgoHelper()
	var statuses []status.Status[any]
	Expect(
		gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &statuses).
			Exec(ctx, n.DB),
	).To(Succeed())
	var kept []string
	for _, st := range statuses {
		if st.Message == "Kept a channel name in text" {
			kept = append(kept, st.Description)
		}
	}
	Expect(kept).To(HaveLen(count))
	for _, description := range kept {
		Expect(description).To(SatisfyAll(
			ContainSubstring("Open the text in the editor to see the path."),
			Not(ContainSubstring(absent)),
		))
	}
}

var _ = Describe("Check: a bare name that the path upgrade keeps", func() {
	DescribeTable(
		"Should write in quotes the path of a channel that a bare name reads beside a "+
			"top-level channel of the name, and read that channel",
		func(ctx SpecContext, place, name, text, want string) {
			n := testutil.NewNode(ctx)
			f := folder(place)
			stored := storeV062(
				ctx,
				n,
				[]string{name, name},
				func(cs []channelv1.Channel) { cs[1].Group = &f.Key },
				f,
			)
			top, held := stored[0].Key(), stored[1].Key()
			Expect(held).To(BeNumerically(">", top))
			arcs := storeArcs(ctx, n, []string{text}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(want))
			compiled := MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
			Expect(compiled.Program.Functions).To(SatisfyAll(
				ContainElement(HaveField("Channels.Read", HaveKey(uint32(held)))),
				Not(ContainElement(
					HaveField("Channels.Read", HaveKey(uint32(top))),
				)),
			))
			expectKept(ctx, n, 0, place)
		},
		Entry(
			"a folder with a space",
			"Stand A",
			"pt",
			"func f() f32 { return pt }",
			"func f() f32 { return 'Stand A.pt' }",
		),
		Entry(
			"a path that an imported module names as a member",
			"math",
			"inf",
			"import math\nfunc f() f32 { return inf }",
			"import math\nfunc f() f32 { return 'math.inf' }",
		),
	)

	It(
		"Should refuse to build an Arc whose raw format string keeps the bare name of a "+
			"channel in a folder beside a top-level channel, with no path named in its "+
			"error or its statuses",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			f := folder(`rig "A"`)
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "pt"},
				func(cs []channelv1.Channel) { cs[1].Group = &f.Key },
				f,
			)
			text := `func f() str { return rf"{pt}" }`
			arcs := storeArcs(ctx, n, []string{text}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
			Expect(
				listsOf(ctx, n, arcs[0])[0],
			).To(Equal([]channel.Key{stored[1].Key()}))
			Expect(l.Arc.CompileProgram(ctx, arcs[0])).Error().
				To(MatchError(movedGuard("pt", f.Name)))
			expectKept(ctx, n, 1, f.Name)
		},
	)

	DescribeTable(
		"Should write in quotes the path that the bare name of an upgraded calculation "+
			"reads, and report no kept name",
		func(ctx SpecContext, top bool) {
			n := testutil.NewNode(ctx)
			f := folder("Stand A")
			names := []string{"pt", "pt_calc"}
			if top {
				names = []string{"pt", "pt", "pt_calc"}
			}
			stored := storeV062(
				ctx,
				n,
				names,
				func(cs []channelv1.Channel) {
					calc := &cs[len(cs)-1]
					calc.Expression = "return pt"
					calc.DataType = telem.Float32T
					calc.Virtual = true
					cs[len(cs)-2].Group = &f.Key
				},
				f,
			)
			l := MustOpenContext(layer.Open(ctx, n))
			c := calculationOf(ctx, n, l.Calculation, stored[len(stored)-1].Key())
			Expect(c.Expression).To(Equal("return 'Stand A.pt'"))
			Expect(c.Reads).To(Equal([]channel.Key{stored[len(stored)-2].Key()}))
			expectKept(ctx, n, 0, "Stand A")
		},
		Entry("a top-level channel with the name", true),
		Entry("no top-level channel with the name", false),
	)

	It("Should give an upgraded calculation whose raw format string keeps the bare "+
		"name of a channel in a folder beside a top-level channel a status, with no "+
		"folder named", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		f := folder(`rig "A"`)
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt", "pt_calc"},
			func(cs []channelv1.Channel) {
				cs[1].Group = &f.Key
				cs[2].Expression = `return rf"{pt}"`
				cs[2].DataType = telem.StringT
				cs[2].Virtual = true
			},
			f,
		)
		l := MustOpenContext(layer.Open(ctx, n))
		StartRun(l.Run)
		c := calculationOf(ctx, n, l.Calculation, stored[2].Key())
		Expect(c.Expression).To(Equal(`return rf"{pt}"`))
		owner := calculation.ResourceID(c.Key)
		Eventually(func(g Gomega) {
			var statuses []status.Status[any]
			g.Expect(
				gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &statuses).
					Exec(ctx, n.DB),
			).To(Succeed())
			var texts []string
			for _, st := range statuses {
				if st.Owner != nil && *st.Owner == owner {
					texts = append(texts, st.Message+"\n"+st.Description)
				}
			}
			g.Expect(texts).To(ContainElement(movedGuard("pt", f.Name)))
		}).Should(Succeed())
		expectKept(ctx, n, 1, f.Name)
	})

	It("Should write the path of the channel with the highest key when only "+
		"channels in folders hold the bare name", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		east, west := folder("east"), folder("west")
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt"},
			func(cs []channelv1.Channel) {
				cs[0].Group = &east.Key
				cs[1].Group = &west.Key
			},
			east,
			west,
		)
		Expect(stored[1].Key()).To(BeNumerically(">", stored[0].Key()))
		arcs := storeArcs(ctx, n, []string{"func f() f32 { return pt }"}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("func f() f32 { return west.pt }"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})
})
