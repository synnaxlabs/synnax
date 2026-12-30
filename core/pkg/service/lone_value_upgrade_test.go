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
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Lone value upgrade", func() {
	It("Should put a value with no effect in a comment, and compile", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		arcs := storeArcs(ctx, n, []string{"func f(x f64) {\n    x * 2\n}"}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal("func f(x f64) {\n    /* x * 2 */\n}"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should keep a value that reads a channel, and warn", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"raw"}, func([]channelv1.Channel) {})
		const text = "func f() {\n    raw * 2\n}"
		arcs := storeArcs(ctx, n, []string{text}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(text))
		var warnings []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().
			Where(status.MatchVariants[any](status.VariantWarning)).
			Entries(&warnings).Exec(ctx, n.DB)).To(Succeed())
		Expect(warnings).To(ContainElement(And(
			HaveField("Message", "Kept a line that Arc no longer accepts"),
			HaveField("Description", And(
				ContainSubstring("this value has no effect"),
				ContainSubstring("line 2, column 5"),
			)),
		)))
	})
})
