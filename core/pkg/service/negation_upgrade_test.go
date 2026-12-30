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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Unsigned negation upgrade", func() {
	const (
		text      = "func f() i64 { return i64(-raw) }"
		rewritten = "func f() i64 { return i64((0 - raw)) }"
	)
	// store stores a u8 channel "raw" and a calculation of it.
	store := func(ctx context.Context, n testutil.Node) []channelv1.Channel {
		GinkgoHelper()
		return storeV062(
			ctx,
			n,
			[]string{"raw", "negated"},
			func(cs []channelv1.Channel) {
				cs[0].DataType = telem.Uint8T
				cs[1].DataType = telem.Uint8T
				cs[1].Expression = "return -raw"
			},
		)
	}

	It("Should rewrite Arcs, graphs, and calculations, and compile them", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := store(ctx, n)
		arcs := storeArcs(ctx, n, []string{text}, []string{"{ return -raw }"})
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(rewritten))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return (0 - raw) }"))
		Expect(expressionOf(ctx, n, stored[1].Key())).To(Equal("return (0 - raw)"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should rewrite an imported file", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		store(ctx, n)
		l := MustOpenContext(layer.Open(ctx, n))
		key := importArcText(ctx, n, l, "arc", "negation", text)
		Expect(sourceOf(ctx, n, key)).To(Equal(rewritten))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})
})
