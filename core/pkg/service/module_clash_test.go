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
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Module clash upgrade", func() {
	// storeIn stores a v0.62 channel with each name in members, in folder f.
	storeIn := func(
		ctx SpecContext,
		n testutil.Node,
		f groupv1.Group,
		members ...string,
	) []channelv1.Channel {
		GinkgoHelper()
		return storeV062(ctx, n, members, func(cs []channelv1.Channel) {
			for i := range cs {
				cs[i].Group = &f.Key
			}
		}, f)
	}

	It(
		"Should change the handle of a top-level folder through which a stored Arc reads a module "+
			"member, so the text and the graph body read the member",
		func(
			ctx SpecContext,
		) {
			n := testutil.NewNode(ctx)
			math := folder("math")
			inf := storeIn(ctx, n, math, "inf")[0]
			arcs := storeArcs(
				ctx,
				n,
				[]string{"import math\nx := math.inf"},
				[]string{"{ return math.inf }"},
			)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(folderOf(ctx, n, math.Key).Handle).To(Equal("math_2"))
			Expect(folderOf(ctx, n, math.Key).Name).To(Equal("math"))
			Expect(renameStatuses(ctx, n)).To(BeEmpty())
			root := func() *symbol.Symbol {
				return symboltestutil.NewRoot(resolver.New(l.Channel, n.DB, nil))
			}
			text := MustSucceed(arc.CompileText(
				ctx,
				arc.Text{Raw: sourceOf(ctx, n, arcs[0])},
				root(),
			))
			body := MustSucceed(arc.CompileGraph(ctx, arc.Graph{
				Functions: ir.Functions{
					{
						Key: "f",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: sourceOf(ctx, n, arcs[1])},
					},
				},
			}, root()))
			for _, prog := range []arc.Program{text, body} {
				deps := MustSucceed(runtime.NewDependencies(ctx, n.DB, l.Channel, prog))
				Expect(deps.Reads.Contains(inf.Key())).To(BeFalse())
			}
		},
	)

	DescribeTable(
		"Should keep the handle of a folder through which no stored Arc reads "+
			"a module member",
		func(ctx SpecContext, name, member, text, body string) {
			n := testutil.NewNode(ctx)
			f := folder(name)
			storeIn(ctx, n, f, member)
			storeArcs(ctx, n, []string{text}, []string{body})
			MustOpenContext(layer.Open(ctx, n))
			Expect(folderOf(ctx, n, f.Key).Handle).To(Equal(name))
			Expect(renameStatuses(ctx, n)).To(BeEmpty())
		},
		Entry("a folder that holds no channel named like the member",
			"math", "other", "import math\nx := math.inf", "{ return math.inf }"),
		Entry("a program that imports no module",
			"math", "inf", "x := math.inf", "{ return 1.0 }"),
		Entry("a head that names no module",
			"stand", "inf", "import math\nx := stand.inf", "{ return stand.inf }"),
	)

	It("Should give the folder the next free suffix when another folder "+
		"took the first", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		first, second := folder("math"), folder("math")
		storeIn(ctx, n, first, "inf")
		storeIn(ctx, n, second, "nan")
		storeArcs(ctx, n, nil, []string{"{ return math.inf + math.nan }"})
		MustOpenContext(layer.Open(ctx, n))
		Expect([]string{
			folderOf(ctx, n, first.Key).Handle,
			folderOf(ctx, n, second.Key).Handle,
		}).To(ConsistOf("math_2", "math_3"))
	})
})
