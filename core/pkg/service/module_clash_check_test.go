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
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: module clash upgrade", func() {
	storeMath := func(ctx SpecContext, n testutil.Node) groupv1.Group {
		GinkgoHelper()
		math := folder("math")
		storeV062(ctx, n, []string{"inf"}, func(cs []channelv1.Channel) {
			cs[0].Group = &math.Key
		}, math)
		return math
	}

	It("Should rename a folder that a stored program reads a module member through "+
		"in a format string", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		math := storeMath(ctx, n)
		arcs := storeArcs(ctx, n, []string{"import math\nx := f\"{math.inf}\""}, nil)
		l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(arc.CompileText(
			ctx,
			arc.Text{Raw: sourceOf(ctx, n, arcs[0])},
			symboltestutil.NewRoot(resolver.New(l.Channel, n.DB)),
		)).Error().ToNot(HaveOccurred())
		Expect(folderName(ctx, n, math.Key)).To(Equal("math_2"))
	})

	It("Should rename a folder that a stored graph body reads a module member through "+
		"in a format string", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		math := storeMath(ctx, n)
		arcs := storeArcs(ctx, n, nil, []string{"{ return f\"{math.inf}\" }"})
		l := MustOpenContext(svctestutil.OpenLayer(ctx, n))
		Expect(arc.CompileGraph(ctx, arc.Graph{
			Functions: ir.Functions{
				{
					Key: "f",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.String()},
					},
					Body: ir.Body{Raw: sourceOf(ctx, n, arcs[0])},
				},
			},
		}, symboltestutil.NewRoot(resolver.New(l.Channel, n.DB)))).
			Error().ToNot(HaveOccurred())
		Expect(folderName(ctx, n, math.Key)).To(Equal("math_2"))
	})
})
