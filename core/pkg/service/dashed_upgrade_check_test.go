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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the upgrade of a subtraction from a module", func() {
	It("Should keep a text that compiles", func(ctx SpecContext) {
		const src = "import m\n" +
			"func f(n f32) i64 {\n    return m.limit-i64(n)\n}\n" +
			"x := f(2)"
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
		storeModule(ctx, n, "export limit := i64(5)")
		spaced := strings.ReplaceAll(src, "limit-", "limit - ")
		arcs := storeArcs(ctx, n, []string{src, spaced}, nil)
		l := MustOpen(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal(spaced))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[1]))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(src))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})
})
