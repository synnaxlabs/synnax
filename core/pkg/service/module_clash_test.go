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
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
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

	It("Should rename a top-level folder through which a stored Arc reads a module "+
		"member, so the text and the graph body read the member", func(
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
		l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(folderName(ctx, n, math.Key)).To(Equal("math_2"))
		Expect(renameStatuses(ctx, n)["math_2"].Description).To(Equal(
			`The upgrade renamed folder "math" to "math_2", because an Arc reads a ` +
				`member of the module "math", and a path through the folder would ` +
				"now also name it. Update each reference to the old name outside " +
				"Synnax.",
		))
		root := func() *symbol.Symbol {
			return symboltestutil.NewRoot(resolver.New(l.Channel, n.DB))
		}
		text := MustSucceed(arc.CompileText(
			ctx,
			arc.Text{Raw: sourceOf(ctx, n, arcs[0])},
			root(),
		))
		body := MustSucceed(arc.CompileGraph(ctx, arc.Graph{
			Functions: ir.Functions{{
				Key:     "f",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
				Body:    ir.Body{Raw: sourceOf(ctx, n, arcs[1])},
			}},
		}, root()))
		for _, prog := range []arc.Program{text, body} {
			deps := MustSucceed(runtime.NewDependencies(ctx, n.DB, l.Channel, prog))
			Expect(deps.Reads.Contains(inf.Key())).To(BeFalse())
		}
	})

	DescribeTable("Should keep the name of a folder through which no stored Arc reads "+
		"a module member",
		func(ctx SpecContext, name, member, text, body string) {
			n := testutil.NewNode(ctx)
			f := folder(name)
			storeIn(ctx, n, f, member)
			storeArcs(ctx, n, []string{text}, []string{body})
			MustOpenContext(svctestutil.OpenLayer(ctx, n))
			Expect(folderName(ctx, n, f.Key)).To(Equal(name))
			Expect(renameStatuses(ctx, n)).To(BeEmpty())
		},
		Entry("a folder that holds no channel named like the member",
			"math", "other", "import math\nx := math.inf", "{ return math.inf }"),
		Entry("a program that imports no module",
			"math", "inf", "x := math.inf", "{ return 1.0 }"),
		Entry("a head that names no module",
			"stand", "inf", "import math\nx := stand.inf", "{ return stand.inf }"),
	)

	It("Should give the folder the next free suffix when another rename of the "+
		"upgrade took the first", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		first, second := folder("math"), folder("math")
		storeIn(ctx, n, first, "inf")
		storeIn(ctx, n, second, "nan")
		storeArcs(ctx, n, nil, []string{"{ return math.inf + math.nan }"})
		MustOpenContext(svctestutil.OpenLayer(ctx, n))
		names := []string{folderName(ctx, n, first.Key), folderName(ctx, n, second.Key)}
		Expect(names).To(ConsistOf("math_2", "math_3"))
		statuses := renameStatuses(ctx, n)
		Expect(statuses["math_2"].Description).
			To(ContainSubstring("another folder beside it held the same name"))
		Expect(statuses["math_3"].Description).
			To(ContainSubstring(`an Arc reads a member of the module "math"`))
	})
})
