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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a bare name that the path upgrade keeps", func() {
	DescribeTable(
		"Should refuse to build the Arc when the bare name reads a top-level "+
			"channel",
		func(ctx SpecContext, place, name, text string) {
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
			Expect(l.Arc.CompileProgram(ctx, arcs[0])).Error().To(MatchError(SatisfyAll(
				ContainSubstring(`"`+name+`"`),
				ContainSubstring(`"`+place+"."+name+`"`),
			)))
		},
		Entry(
			"a folder that Arc cannot read",
			"Stand A",
			"pt",
			"func f() f32 { return pt }",
		),
		Entry(
			"a path that an imported module names as a member",
			"math",
			"inf",
			"import math\nfunc f() f32 { return inf }",
		),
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
