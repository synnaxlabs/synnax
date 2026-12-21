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
	"fmt"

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

// keptGuard returns a matcher for the stored text of a compile that reads by the bare
// name name a listed channel in a folder that Arc cannot read by its path. top is
// whether a top-level channel has the name. The text names none of absent and no folder
// rename.
func keptGuard(name string, top bool, absent ...string) OmegaMatcher {
	text := fmt.Sprintf(
		"%q read a channel in a folder that Arc cannot read by its path, but a "+
			"bare name now reads only a channel that is not in a folder",
		name,
	)
	suffix := text + ", and no such channel has the name"
	guard := ContainSubstring(suffix)
	if top {
		guard = SatisfyAll(ContainSubstring(text), Not(ContainSubstring(suffix)))
	}
	matchers := make([]OmegaMatcher, 0, 3+len(absent))
	matchers = append(
		matchers,
		guard,
		ContainSubstring("open it in the editor to see the channel and how to fix it"),
		Not(ContainSubstring("rename the folder")),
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
		"Should refuse to build the Arc when the bare name reads a top-level "+
			"channel, with no path named in its error or its statuses",
		func(ctx SpecContext, place, name, text, absent string, kept int) {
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
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
			Expect(listsOf(ctx, n, arcs[0])[0]).To(Equal([]channel.Key{held}))
			Expect(l.Arc.CompileProgram(ctx, arcs[0])).Error().
				To(MatchError(keptGuard(name, true, absent)))
			expectKept(ctx, n, kept, absent)
		},
		Entry(
			"a folder that Arc cannot read",
			"Stand A",
			"pt",
			"func f() f32 { return pt }",
			"Stand A",
			0,
		),
		Entry(
			"a path that an imported module names as a member",
			"math",
			"inf",
			"import math\nfunc f() f32 { return inf }",
			"math.inf",
			1,
		),
	)

	DescribeTable(
		"Should give an upgraded calculation of a bare name that a channel in a "+
			"folder that Arc cannot read holds a status, and report the kept name, "+
			"with no folder named",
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
			Expect(c.Expression).To(Equal("return pt"))
			owner := calculation.ResourceID(c.Key)
			statusText := func() string {
				GinkgoHelper()
				var statuses []status.Status[any]
				Expect(
					gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &statuses).
						Exec(ctx, n.DB),
				).To(Succeed())
				for _, st := range statuses {
					if st.Owner != nil && *st.Owner == owner {
						return st.Message + "\n" + st.Description
					}
				}
				return ""
			}
			Eventually(statusText).Should(keptGuard("pt", top, "Stand A"))
			expectKept(ctx, n, 1, "Stand A")
		},
		Entry("a top-level channel with the name", true),
		Entry("no top-level channel with the name", false),
	)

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
