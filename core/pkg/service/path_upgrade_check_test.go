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
	"github.com/synnaxlabs/arc"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a bare name that the path upgrade keeps", func() {
	DescribeTable("Should refuse to compile the bare name when a top-level channel "+
		"holds it",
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
			l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
			Expect(listsOf(ctx, n, arcs[0])[0]).To(Equal([]channel.Key{held}))
			Expect(arc.CompileText(
				ctx,
				arc.Text{Raw: text},
				symboltestutil.NewRoot(l.Channel.NewArcSymbolResolver(n.DB)),
			)).Error().To(MatchError(ContainSubstring(`no channel at "` + name + `"`)))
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
})
